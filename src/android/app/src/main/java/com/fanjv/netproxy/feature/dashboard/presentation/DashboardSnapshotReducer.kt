package com.fanjv.netproxy.feature.dashboard.presentation

import com.fanjv.netproxy.core.module.ServiceStatusSnapshot

/** 将服务快照归并为仪表盘状态。 */
internal class DashboardSnapshotReducer(
    private val totalMemoryBytes: Long
) {
    private var lastCpuSample: Pair<Long, Long>? = null
    private var lastCoreStartedAtMillis: Long = 0L
    private var lastPid: Int? = null

    fun reduce(
        current: CatalogDashboardUiState,
        service: ServiceStatusSnapshot,
        nowMillis: Long,
        localAddress: String
    ): CatalogDashboardUiState {
        val nowSeconds = nowMillis / 1000
        val displayedReadyAt = service.readyAt
        val isReady = service.state == "ready"
        val displayedUptime = if (displayedReadyAt > 0 && isReady) {
            (nowSeconds - displayedReadyAt).coerceAtLeast(0)
        } else {
            service.uptimeSeconds
        }
        val coreRestarted =
            (service.coreStartedAtMillis > 0 && lastCoreStartedAtMillis > 0 &&
                service.coreStartedAtMillis != lastCoreStartedAtMillis) ||
                (service.pid != null && lastPid != null && service.pid != lastPid)
        val cpuSample = service.processCpuTicks to service.systemCpuTicks
        val previousCpu = if (isReady && !coreRestarted) lastCpuSample else null
        val cpuUsage = if (previousCpu != null) {
            val processDelta = (cpuSample.first - previousCpu.first).coerceAtLeast(0)
            val systemDelta = (cpuSample.second - previousCpu.second).coerceAtLeast(0)
            if (systemDelta > 0) {
                (processDelta.toDouble() / systemDelta * service.cpuCount.coerceAtLeast(1) * 100)
                    .toFloat()
            } else 0f
        } else 0f
        val memoryUsage = if (totalMemoryBytes > 0) {
            service.memoryBytes.toFloat() / totalMemoryBytes.toFloat() * 100f
        } else 0f
        val traffic = service.downloadTotal to service.uploadTotal

        if (isReady) {
            lastCpuSample = cpuSample
            lastCoreStartedAtMillis = service.coreStartedAtMillis
            lastPid = service.pid
        } else {
            lastCpuSample = null
            lastCoreStartedAtMillis = 0L
            lastPid = null
        }

        return current.copy(
            loading = false,
            serviceStatusKnown = true,
            serviceState = service.state,
            serviceError = service.error,
            readyAt = displayedReadyAt,
            uptimeSeconds = displayedUptime,
            outboundMode = service.outboundMode,
            availableOutboundModes = service.availableOutboundModes.toList(),
            downloadTotal = traffic.first,
            uploadTotal = traffic.second,
            cpuUsage = cpuUsage,
            memoryUsage = memoryUsage,
            internalIp = localAddress
        )
    }
}
