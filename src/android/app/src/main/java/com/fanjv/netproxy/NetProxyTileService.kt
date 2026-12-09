package com.fanjv.netproxy

import android.graphics.drawable.Icon
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch

/** 快捷设置磁贴：一键切换代理服务的启停，并同步磁贴状态。 */
class NetProxyTileService : TileService() {

    private val serviceScope = CoroutineScope(Dispatchers.Main + SupervisorJob())
    private var refreshJob: Job? = null
    private var toggleJob: Job? = null
    private var lastKnownRunning: Boolean? = null

    private val repository
        get() = (application as NetProxyApplication).container.serviceRepository

    override fun onStartListening() {
        super.onStartListening()
        refreshTile()
    }

    override fun onStopListening() {
        super.onStopListening()
        refreshJob?.cancel()
        refreshJob = null
    }

    override fun onClick() {
        super.onClick()
        if (toggleJob?.isActive == true) return

        val previousRunning = lastKnownRunning ?: when (qsTile?.state) {
            Tile.STATE_ACTIVE -> true
            Tile.STATE_INACTIVE -> false
            else -> false
        }
        val targetRunning = !previousRunning

        refreshJob?.cancel()
        lastKnownRunning = targetRunning
        applyTileState(targetRunning)

        toggleJob = serviceScope.launch {
            val actionSucceeded = try {
                repository.action(if (targetRunning) "start" else "stop")
                true
            } catch (error: Exception) {
                if (error is CancellationException) throw error
                false
            }
            if (!syncTileState() && !actionSucceeded) {
                // 启停请求与状态回读均失败时回滚乐观状态，避免磁贴长期停留在错误状态。
                lastKnownRunning = previousRunning
                applyTileState(previousRunning)
            }
        }
    }

    private fun refreshTile() {
        if (toggleJob?.isActive == true) return
        refreshJob?.cancel()
        refreshJob = serviceScope.launch {
            syncTileState()
        }
    }

    private suspend fun syncTileState(): Boolean {
        return try {
            val isRunning = repository.status().state in
                    setOf("preparing", "starting", "ready")
            lastKnownRunning = isRunning
            applyTileState(isRunning)
            true
        } catch (error: Exception) {
            if (error is CancellationException) throw error
            false
        }
    }

    private fun applyTileState(isRunning: Boolean) {
        val tile = qsTile ?: return
        tile.state = if (isRunning) Tile.STATE_ACTIVE else Tile.STATE_INACTIVE
        tile.icon = Icon.createWithResource(
            this,
            if (isRunning) R.drawable.ic_qs_active else R.drawable.ic_qs_inactive
        )
        tile.updateTile()
    }

    override fun onDestroy() {
        super.onDestroy()
        serviceScope.cancel()
    }
}
