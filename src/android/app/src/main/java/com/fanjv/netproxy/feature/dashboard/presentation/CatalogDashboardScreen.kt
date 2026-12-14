package com.fanjv.netproxy.feature.dashboard.presentation

import android.icu.text.MeasureFormat
import android.icu.util.Measure
import android.icu.util.MeasureUnit

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.systemBars
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.fanjv.netproxy.R
import com.fanjv.netproxy.core.module.ModuleConnectionState
import com.fanjv.netproxy.core.ui.component.AppContentCard
import com.fanjv.netproxy.core.ui.component.AppSnackbarHost
import com.fanjv.netproxy.core.ui.component.BlurredBar
import com.fanjv.netproxy.core.ui.component.LocalModuleAvailability
import com.fanjv.netproxy.core.ui.component.SnackbarNoticeEffect
import com.fanjv.netproxy.core.ui.component.WarningCard
import com.fanjv.netproxy.core.ui.component.rememberAppSnackbarHostState
import com.fanjv.netproxy.core.ui.component.rememberBlurBackdrop
import com.fanjv.netproxy.core.ui.component.appBarOverscroll
import com.fanjv.netproxy.core.ui.resolve
import top.yukonga.miuix.kmp.basic.MiuixScrollBehavior
import top.yukonga.miuix.kmp.basic.Scaffold
import top.yukonga.miuix.kmp.basic.HorizontalDivider
import top.yukonga.miuix.kmp.basic.Text
import com.fanjv.netproxy.core.ui.component.AppTopAppBar as TopAppBar
import top.yukonga.miuix.kmp.blur.layerBackdrop
import com.fanjv.netproxy.core.ui.component.AppDropdown as OverlayDropdownPreference
import top.yukonga.miuix.kmp.theme.MiuixTheme
import top.yukonga.miuix.kmp.theme.MiuixTheme.colorScheme
import top.yukonga.miuix.kmp.utils.scrollEndHaptic
import com.fanjv.netproxy.core.ui.formatBytes

/** 新仪表盘：完整就绪时间以模块状态机为准，运行数据来自本机控制接口。 */
@Composable
internal fun CatalogDashboardScreen(
    bottomPadding: androidx.compose.ui.unit.Dp = 0.dp,
    onReconnect: () -> Unit = {},
    viewModel: CatalogDashboardViewModel,
) {
    val state by viewModel.state.collectAsStateWithLifecycle()
    val availability = LocalModuleAvailability.current
    val snackbarHostState = rememberAppSnackbarHostState()
    val scrollBehavior = MiuixScrollBehavior()
    val backdrop = rememberBlurBackdrop()
    val barColor = if (backdrop != null) Color.Transparent else colorScheme.surface
    val noModuleMessage =
        if (availability?.state == ModuleConnectionState.UNTRUSTED) stringResource(R.string.module_identity_failed)
        else "${stringResource(R.string.no_module_title)}\n${stringResource(R.string.no_module_summary)}"

    SnackbarNoticeEffect(
        eventId = state.noticeId,
        message = state.notice.resolve(),
        isError = false,
        hostState = snackbarHostState,
        onConsumed = viewModel::clearNotice,
    )

    Scaffold(
        snackbarHost = {
            AppSnackbarHost(snackbarHostState, Modifier.padding(bottom = bottomPadding))
        },
        topBar = {
            BlurredBar(backdrop) {
                TopAppBar(
                    color = barColor,
                    title = stringResource(R.string.dashboard),
                    scrollBehavior = scrollBehavior
                )
            }
        },
        contentWindowInsets = WindowInsets.systemBars.only(WindowInsetsSides.Horizontal)
    ) { innerPadding ->
        Box(modifier = if (backdrop != null) Modifier.layerBackdrop(backdrop) else Modifier) {
            LazyColumn(
                modifier = Modifier
                    .fillMaxSize()
                    .scrollEndHaptic()
                    .appBarOverscroll(scrollBehavior)
                    .nestedScroll(scrollBehavior.nestedScrollConnection)
                    .padding(horizontal = 12.dp),
                contentPadding = innerPadding,
                overscrollEffect = null
            ) {
                if (state.connection != null && !state.connected) {
                    item(key = "warning_disconnected") {
                        DashboardWarning(noModuleMessage, onReconnect)
                    }
                } else if ((!state.serviceStatusKnown || state.serviceState == "failed") && state.serviceError.isNotBlank()) {
                    item(key = "warning_error") { DashboardWarning(state.serviceError) }
                }

                item(key = "speed_chart") {
                    val serviceSummary = when {
                        state.isStarting -> stringResource(R.string.service_starting)
                        state.isStopping -> stringResource(R.string.service_stopping)
                        state.connected && !state.loading && !state.serviceStatusKnown &&
                            (state.serviceError.isNotBlank() || !state.showRunningCard) ->
                            stringResource(R.string.dashboard_service_status_unavailable)
                        state.isReady -> stringResource(
                            R.string.dashboard_service_up,
                            formatUptime(state.uptimeSeconds)
                        )
                        state.serviceState == "failed" -> stringResource(R.string.dashboard_service_failed)
                        else -> stringResource(R.string.dashboard_service_stopped)
                    }
                    SpeedChartCard(
                        downloadSpeed = if (state.serviceStatusKnown) formatRate(state.downloadBytesPerSecond) else "—",
                        uploadSpeed = if (state.serviceStatusKnown) formatRate(state.uploadBytesPerSecond) else "—",
                        trafficSamples = if (state.serviceStatusKnown) state.trafficSamples else emptyList(),
                        statusSummary = serviceSummary,
                        isRunning = state.showRunningCard,
                        serviceTransitioning = state.isStarting || state.isStopping,
                        serviceControlEnabled = state.canToggleService,
                        modifier = Modifier.padding(top = 12.dp),
                        uptimeReadyAt = state.readyAt.takeIf { state.isReady && it > 0 },
                        onToggleService = viewModel::toggleService,
                    )
                }

                item(key = "spacer_stats") { Spacer(Modifier.height(12.dp)) }
                item(key = "system_stats") {
                    SystemStatsSection(
                        cpuUsage = state.cpuUsage,
                        memoryUsage = state.memoryUsage
                    )
                }

                item(key = "spacer_info") { Spacer(Modifier.height(12.dp)) }
                item(key = "network_info") {
                    AppContentCard(modifier = Modifier.fillMaxWidth()) {
                        InfoRow(
                            title = stringResource(R.string.dashboard_lan_ip),
                            content = state.internalIp.takeUnless { it.isBlank() || it == "--" }
                                ?: stringResource(R.string.dashboard_lan_ip_unavailable),
                        )
                        HorizontalDivider(
                            modifier = Modifier.padding(horizontal = 16.dp),
                            thickness = Dp.Hairline,
                            color = colorScheme.onSurface.copy(alpha = 0.08f),
                        )
                        val uploadTotal = formatBytes(state.uploadTotal)
                        val downloadTotal = formatBytes(state.downloadTotal)
                        InfoRow(
                            title = stringResource(R.string.dashboard_total_traffic),
                            content = stringResource(R.string.dashboard_traffic, uploadTotal, downloadTotal),
                            compactContent = "↑ $uploadTotal · ↓ $downloadTotal",
                        )
                    }
                }

                item(key = "spacer_mode") { Spacer(Modifier.height(12.dp)) }
                item(key = "outbound_mode") {
                    AppContentCard(modifier = Modifier.fillMaxWidth()) {
                        val modeValues = state.availableOutboundModes
                        val modeLabels = modeValues.map { mode ->
                            when (mode) {
                                "Rule" -> stringResource(R.string.dashboard_mode_rule)
                                "Proxy" -> stringResource(R.string.dashboard_mode_proxy)
                                "Direct" -> stringResource(R.string.dashboard_mode_direct)
                                "RuleAllowAds" -> stringResource(R.string.dashboard_mode_rule_allow_ads)
                                else -> mode
                            }
                        }
                        val selectedModeIndex = modeValues.indexOf(state.outboundMode)
                        val modeItems = if (selectedModeIndex >= 0) {
                            modeLabels
                        } else {
                            listOf(
                                if (state.outboundMode == "unknown") stringResource(R.string.dashboard_mode_unknown)
                                else state.outboundMode
                            ) + modeLabels
                        }
                        OverlayDropdownPreference(
                            title = stringResource(R.string.dashboard_outbound_mode),
                            enabled = availability?.available == true && !state.loading,
                            items = modeItems,
                            selectedIndex = if (selectedModeIndex >= 0) selectedModeIndex else 0,
                            onSelectedIndexChange = { index ->
                                val actualIndex = if (selectedModeIndex >= 0) index else index - 1
                                modeValues.getOrNull(actualIndex)?.let(viewModel::setMode)
                            }
                        )
                    }
                }
                item(key = "spacer_bottom") { Spacer(Modifier.height(80.dp + bottomPadding)) }
            }
        }
    }
}

@Composable
private fun SystemStatsSection(cpuUsage: Float, memoryUsage: Float) {
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        ResourceUsageCard(
            modifier = Modifier.weight(1f),
            title = stringResource(R.string.cpu_usage),
            percent = cpuUsage,
        )
        ResourceUsageCard(
            modifier = Modifier.weight(1f),
            title = stringResource(R.string.mem_usage),
            percent = memoryUsage,
        )
    }
}

@Composable
private fun ResourceUsageCard(
    modifier: Modifier,
    title: String,
    percent: Float,
) {
    val clamped = (percent / 100f).coerceIn(0f, 1f)
    val animatedProgress by animateFloatAsState(
        targetValue = clamped,
        animationSpec = tween(durationMillis = 350),
        label = "usage_progress",
    )
    val targetAccent = when {
        percent >= 90f -> colorScheme.error
        percent >= 75f -> Color(0xFFE8981A)
        else -> colorScheme.primary
    }
    val accent by animateColorAsState(
        targetValue = targetAccent,
        animationSpec = tween(durationMillis = 250),
        label = "usage_accent",
    )
    AppContentCard(
        modifier = modifier,
        insideMargin = PaddingValues(16.dp)
    ) {
        Text(
            text = title,
            style = MiuixTheme.textStyles.footnote1,
            color = colorScheme.onSurfaceVariantSummary,
        )
        val baseHeadline = MiuixTheme.textStyles.headline1
        val valueStyle = remember(baseHeadline) {
            baseHeadline.copy(fontWeight = FontWeight.SemiBold, fontFeatureSettings = "tnum")
        }
        Text(
            text = "%.1f%%".format(percent),
            modifier = Modifier.padding(top = 6.dp),
            style = valueStyle,
            color = colorScheme.onSurface,
        )
        Box(
            modifier = Modifier
                .padding(top = 12.dp)
                .fillMaxWidth()
                .height(4.dp)
                .clip(CircleShape)
                .background(colorScheme.onSurface.copy(alpha = 0.08f))
        ) {
            if (animatedProgress > 0f) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth(animatedProgress)
                        .height(4.dp)
                        .clip(CircleShape)
                        .background(accent)
                )
            }
        }
    }
}

@Composable
private fun DashboardWarning(message: String, onClick: (() -> Unit)? = null) {
    WarningCard(
        message = message,
        onClick = onClick,
        modifier = Modifier
            .padding(top = 12.dp)
            .fillMaxWidth(),
    )
}

@Composable
internal fun formatUptime(seconds: Long): String {
    val locale = LocalConfiguration.current.locales[0]
    val formatter = remember(locale) { MeasureFormat.getInstance(locale, MeasureFormat.FormatWidth.WIDE) }
    val hours = seconds / 3600
    val minutes = seconds % 3600 / 60
    return when {
        hours >= 24 && hours % 24 != 0L -> formatter.formatMeasures(
            Measure(hours / 24, MeasureUnit.DAY), Measure(hours % 24, MeasureUnit.HOUR),
        )
        hours >= 24 -> formatter.formatMeasures(Measure(hours / 24, MeasureUnit.DAY))
        hours > 0 && minutes > 0 -> formatter.formatMeasures(
            Measure(hours, MeasureUnit.HOUR), Measure(minutes, MeasureUnit.MINUTE),
        )
        hours > 0 -> formatter.formatMeasures(Measure(hours, MeasureUnit.HOUR))
        minutes > 0 -> formatter.formatMeasures(Measure(minutes, MeasureUnit.MINUTE))
        else -> formatter.formatMeasures(Measure(seconds.coerceAtLeast(0), MeasureUnit.SECOND))
    }
}

private fun formatRate(bytes: Long): String = "${formatBytes(bytes)}/s"
