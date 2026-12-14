package com.fanjv.netproxy.core.module

import android.app.ActivityManager
import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.fanjv.netproxy.core.api.ModuleApiClient
import com.fanjv.netproxy.core.api.ModuleApiException
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.delay
import kotlinx.coroutines.channels.awaitClose
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.callbackFlow
import kotlinx.coroutines.flow.conflate
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.flowOn
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import java.net.Inet4Address
import java.net.NetworkInterface

internal enum class ModuleConnectionState { READY, UNAVAILABLE, UNTRUSTED }
internal data class ModuleAvailability(val state: ModuleConnectionState) {
    val available: Boolean get() = state == ModuleConnectionState.READY
}

internal interface ModuleEnvironment {
    val totalMemoryBytes: Long
    suspend fun availability(): ModuleAvailability
    suspend fun reconnect(address: String)
}

/**
 * 模块可用性在进入前台时探测一次；失败才在有限窗口内退避重试，
 * 可用后立即停止，不维持常驻定时器。恢复前台会重新探测。
 */
internal class ModuleAccessViewModel(
    private val environment: ModuleEnvironment,
    scope: CoroutineScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate),
    private val retryDelayMillis: Long = 2_000L,
    private val maxRetryDelayMillis: Long = 15_000L,
) : ViewModel(scope) {
    private val _state = MutableStateFlow<ModuleAvailability?>(null)
    val state = _state.asStateFlow()
    private val probeMutex = Mutex()
    private var probeJob: Job? = null
    private var watchJob: Job? = null

    /** 进入前台探测一次；仅在失败时退避重试，可用后不再占用定时器。 */
    fun watch() {
        if (watchJob?.isActive == true) return
        watchJob = viewModelScope.launch {
            var retry = retryDelayMillis
            repeat(MAX_ATTEMPTS) { attempt ->
                refresh()
                probeJob?.join()
                if (_state.value?.available == true) return@launch
                if (attempt == MAX_ATTEMPTS - 1) return@launch
                delay(retry)
                retry = (retry * 2).coerceAtMost(maxRetryDelayMillis)
            }
        }
    }

    fun stop() {
        watchJob?.cancel()
        watchJob = null
    }

    suspend fun reconnect(address: String) {
        watchJob?.cancel()
        watchJob = null
        probeJob?.cancelAndJoin()
        probeMutex.withLock {
            environment.reconnect(address)
            _state.value = ModuleAvailability(ModuleConnectionState.READY)
        }
    }

    fun refresh() {
        if (probeJob?.isActive == true) return
        probeJob = viewModelScope.launch { probe() }
    }

    private suspend fun probe(): ModuleAvailability = probeMutex.withLock {
        val next = try {
            environment.availability()
        } catch (error: CancellationException) {
            throw error
        } catch (_: Exception) {
            ModuleAvailability(ModuleConnectionState.UNAVAILABLE)
        }
        _state.value = next
        next
    }

    private companion object {
        /** 失败窗口约 29 秒（2+4+8+15），覆盖服务重启与凭据重新交付。 */
        const val MAX_ATTEMPTS = 5
    }
}

internal class AndroidModuleEnvironment(
    context: Context,
    private val client: ModuleApiClient
) : ModuleEnvironment {
    override val totalMemoryBytes: Long = ActivityManager.MemoryInfo().also { info ->
        (context.getSystemService(Context.ACTIVITY_SERVICE) as? ActivityManager)
            ?.getMemoryInfo(info)
    }.totalMem

    // 内网地址不一定在默认网络上。沿用网卡顺序，只在前台订阅和网络变化时重新枚举。
    val localAddresses = callbackFlow<Unit> {
        trySend(Unit)
        val manager = context.getSystemService(ConnectivityManager::class.java)
        if (manager == null) {
            close()
            return@callbackFlow
        }
        val callback = object : ConnectivityManager.NetworkCallback() {
            override fun onLinkPropertiesChanged(network: Network, linkProperties: LinkProperties) {
                trySend(Unit)
            }

            override fun onLost(network: Network) {
                trySend(Unit)
            }
        }
        try {
            val request = NetworkRequest.Builder().removeCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN).build()
            manager.registerNetworkCallback(request, callback)
        } catch (_: RuntimeException) {
            // 系统拒绝注册时仍提供初始地址，不影响服务事件。
            close()
            return@callbackFlow
        }
        awaitClose { runCatching { manager.unregisterNetworkCallback(callback) }.getOrNull() }
    }.conflate().map {
        runCatching {
            NetworkInterface.getNetworkInterfaces().asSequence()
                .filter { it.isUp && !it.isLoopback }
                .flatMap { it.inetAddresses.asSequence() }
                .firstOrNull { it is Inet4Address && !it.isLoopbackAddress }
                ?.hostAddress ?: "--"
        }.getOrDefault("--")
    }.distinctUntilChanged().flowOn(Dispatchers.IO)

    /**
     * 只用无副作用的 `/info` 判定就绪。后台停止服务、应用配置或重新交付凭据时会短暂拒绝连接，
     * 单次失败不足以判定不可用：短暂退避重试可让界面沿用上一次状态，避免闪出未连接页面。
     * 凭据失配由传输层清除已保存的交付版本，下一次探测会重新交付并自行恢复。
     */
    override suspend fun availability(): ModuleAvailability {
        var lastCode = ""
        for (attempt in 1..PROBE_ATTEMPTS) {
            try {
                client.get("/info")
                return ModuleAvailability(ModuleConnectionState.READY)
            } catch (error: CancellationException) {
                throw error
            } catch (error: ModuleApiException) {
                lastCode = error.resultCode
            } catch (_: Exception) {
                lastCode = "api.connection_failed"
            }
            if (attempt < PROBE_ATTEMPTS) delay(PROBE_DELAYS[attempt - 1])
        }
        return ModuleAvailability(
            if (lastCode == "api.unauthorized") ModuleConnectionState.UNTRUSTED
            else ModuleConnectionState.UNAVAILABLE
        )
    }

    override suspend fun reconnect(address: String) = client.reconnect(address)

    private companion object {
        const val PROBE_ATTEMPTS = 3
        val PROBE_DELAYS = longArrayOf(200, 700)
    }
}
