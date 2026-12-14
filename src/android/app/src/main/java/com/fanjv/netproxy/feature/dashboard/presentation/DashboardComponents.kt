package com.fanjv.netproxy.feature.dashboard.presentation

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.text.TextAutoSize
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.text
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.delay
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.fanjv.netproxy.R
import com.fanjv.netproxy.core.ui.component.AppContentCard
import top.yukonga.miuix.kmp.basic.BasicComponentDefaults
import top.yukonga.miuix.kmp.basic.HorizontalDivider
import top.yukonga.miuix.kmp.basic.Text
import androidx.compose.ui.unit.Dp
import top.yukonga.miuix.kmp.preference.SwitchPreference
import top.yukonga.miuix.kmp.theme.MiuixTheme
import top.yukonga.miuix.kmp.theme.MiuixTheme.colorScheme

private val DefaultDownloadColor = Color(0xFF0D84FF)
private val UploadColor = Color(0xFF2CC26B)

/** 服务状态、实时速率与最近流量趋势。 */
@Composable
internal fun SpeedChartCard(
    downloadSpeed: String,
    uploadSpeed: String,
    trafficSamples: List<TrafficSample>,
    statusSummary: String,
    isRunning: Boolean,
    serviceTransitioning: Boolean,
    serviceControlEnabled: Boolean,
    modifier: Modifier = Modifier,
    uptimeReadyAt: Long? = null,
    onToggleService: () -> Unit = {},
) {
    AppContentCard(modifier = modifier.fillMaxWidth()) {
        Column {
            SwitchPreference(
                title = stringResource(R.string.service_status),
                titleColor = if (serviceTransitioning) {
                    BasicComponentDefaults.titleColor(disabledColor = colorScheme.onBackground)
                } else BasicComponentDefaults.titleColor(),
                summary = if (uptimeReadyAt != null) uptimeSummary(uptimeReadyAt) else statusSummary,
                summaryColor = if (serviceTransitioning) {
                    BasicComponentDefaults.summaryColor(disabledColor = colorScheme.onSurfaceVariantSummary)
                } else BasicComponentDefaults.summaryColor(),
                checked = isRunning,
                enabled = serviceControlEnabled,
                onCheckedChange = { if (serviceControlEnabled) onToggleService() }
            )
            AnimatedVisibility(
                visible = isRunning,
                enter = expandVertically() + fadeIn(),
                exit = shrinkVertically() + fadeOut()
            ) {
                val downloadColor = if (MiuixTheme.isDynamicColor) colorScheme.primary else DefaultDownloadColor
                Column {
                    HorizontalDivider(
                        modifier = Modifier.padding(horizontal = 16.dp).padding(bottom = 12.dp),
                        thickness = Dp.Hairline,
                        color = colorScheme.onSurface.copy(alpha = 0.08f),
                    )
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(horizontal = 16.dp)
                            .padding(bottom = 8.dp),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        SpeedLabel(stringResource(R.string.dashboard_download), downloadSpeed, downloadColor, Modifier.weight(1f), Alignment.Start)
                        SpeedLabel(stringResource(R.string.dashboard_upload), uploadSpeed, UploadColor, Modifier.weight(1f), Alignment.End)
                    }
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(112.dp)
                            .padding(horizontal = 16.dp)
                            .padding(bottom = 15.dp),
                        contentAlignment = Alignment.Center
                    ) {
                        SpeedChart(
                            trafficSamples = trafficSamples,
                            downloadColor = downloadColor,
                            modifier = Modifier.fillMaxSize()
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun SpeedLabel(
    label: String,
    value: String,
    color: Color,
    modifier: Modifier,
    alignment: Alignment.Horizontal = Alignment.Start,
) {
    val baseStyle = MiuixTheme.textStyles.body2
    val tabularStyle = remember(baseStyle) { baseStyle.copy(fontFeatureSettings = "tnum") }
    Row(
        modifier = modifier,
        horizontalArrangement = Arrangement.spacedBy(
            6.dp,
            if (alignment == Alignment.End) Alignment.End else Alignment.Start
        ),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(
            modifier = Modifier
                .size(6.dp)
                .background(color, CircleShape)
        )
        Text(
            text = buildAnnotatedString {
                withStyle(SpanStyle(color = color)) { append(label) }
                append(" ")
                append(value)
            },
            style = tabularStyle,
            color = colorScheme.onSurfaceVariantActions,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/** 将最近一段流量采样绘制为双折线。 */
@Composable
private fun SpeedChart(
    trafficSamples: List<TrafficSample>,
    downloadColor: Color,
    modifier: Modifier = Modifier
) {
    val geometry = remember(trafficSamples) { trafficChartGeometry(trafficSamples) }
    var fromGeometry by remember { mutableStateOf(geometry) }
    var targetGeometry by remember { mutableStateOf(geometry) }
    val animationProgress = remember { Animatable(1f) }
    LaunchedEffect(geometry) {
        fromGeometry = targetGeometry
        targetGeometry = geometry
        animationProgress.snapTo(0f)
        animationProgress.animateTo(
            targetValue = 1f,
            animationSpec = tween(durationMillis = 700, easing = FastOutSlowInEasing)
        )
    }
    val gridColor = colorScheme.onSurfaceVariantActions.copy(alpha = 0.12f)
    val density = LocalDensity.current
    val gridStrokeWidth = remember(density) { with(density) { 1.dp.toPx() } }
    val lineStroke = remember(density) {
        Stroke(
            width = with(density) { 2.dp.toPx() },
            cap = StrokeCap.Round,
            join = StrokeJoin.Round
        )
    }
    val linePath = remember { Path() }
    val fillPath = remember { Path() }
    val downloadBrush = remember(downloadColor) {
        Brush.verticalGradient(listOf(downloadColor.copy(alpha = 0.24f), Color.Transparent))
    }
    val uploadBrush = remember {
        Brush.verticalGradient(listOf(UploadColor.copy(alpha = 0.15f), Color.Transparent))
    }
    // 动画进度仅在绘制阶段读取，避免 60/120fps 动画触发高频重组与 Path/Brush 分配。
    Canvas(modifier = modifier) {
        val width = size.width
        val height = size.height
        for (line in 1..3) {
            val y = height * line / 4f
            drawLine(
                color = gridColor,
                start = Offset(0f, y),
                end = Offset(width, y),
                strokeWidth = gridStrokeWidth
            )
        }

        val progress = animationProgress.value.coerceIn(0f, 1f)
        fun drawSeries(fromPoints: List<Offset>, toPoints: List<Offset>, color: Color, brush: Brush) {
            val count = toPoints.size
            if (count == 0) return
            fun pointX(index: Int): Float {
                val target = toPoints[index].x
                val start = if (progress < 1f && index < fromPoints.size) fromPoints[index].x else target
                return (start + (target - start) * progress) * width
            }
            fun pointY(index: Int): Float {
                val target = toPoints[index].y
                val start = if (progress < 1f && index < fromPoints.size) fromPoints[index].y else target
                return (1f - (start + (target - start) * progress)) * height
            }

            linePath.rewind()
            val firstX = pointX(0)
            val firstY = pointY(0)
            linePath.moveTo(firstX, firstY)
            for (index in 1 until count - 1) {
                val currX = pointX(index)
                val currY = pointY(index)
                val nextX = pointX(index + 1)
                val nextY = pointY(index + 1)
                linePath.quadraticTo(currX, currY, (currX + nextX) * 0.5f, (currY + nextY) * 0.5f)
            }
            val lastX = if (count > 1) pointX(count - 1) else firstX
            if (count > 1) {
                linePath.lineTo(lastX, pointY(count - 1))
            }

            fillPath.rewind()
            fillPath.addPath(linePath)
            fillPath.lineTo(lastX, height)
            fillPath.lineTo(firstX, height)
            fillPath.close()

            drawPath(path = fillPath, brush = brush)
            drawPath(path = linePath, color = color, style = lineStroke)
        }
        drawSeries(fromGeometry.download, targetGeometry.download, downloadColor, downloadBrush)
        drawSeries(fromGeometry.upload, targetGeometry.upload, UploadColor, uploadBrush)
    }
}

/** 仪表盘中的单行摘要。 */
@Composable
internal fun InfoRow(title: String, content: String, compactContent: String? = null) {
    val baseValueStyle = MiuixTheme.textStyles.body2
    val valueStyle = remember(baseValueStyle, compactContent != null) {
        if (compactContent != null) baseValueStyle.copy(fontFeatureSettings = "tnum") else baseValueStyle
    }
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(16.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp)
    ) {
        Text(
            title,
            modifier = Modifier.weight(1f),
            style = MiuixTheme.textStyles.body1,
            maxLines = if (compactContent == null) Int.MAX_VALUE else 1,
            overflow = TextOverflow.Ellipsis,
        )
        Text(
            compactContent ?: content,
            modifier = Modifier.weight(if (compactContent == null) 1.4f else 2f)
                .then(if (compactContent == null) Modifier else Modifier.clearAndSetSemantics {
                    text = AnnotatedString(content)
                }),
            textAlign = TextAlign.End,
            style = valueStyle,
            autoSize = compactContent?.let { TextAutoSize.StepBased(minFontSize = 11.sp, maxFontSize = valueStyle.fontSize) },
            maxLines = if (compactContent == null) Int.MAX_VALUE else 1,
            overflow = TextOverflow.Ellipsis,
            color = colorScheme.onSurfaceVariantActions
        )
    }
}

/**
 * 运行时长按秒独立渲染：只有这张卡片重组，不再每秒复制整页 UiState 触发所有列表项刷新。
 */
@Composable
private fun uptimeSummary(readyAt: Long): String {
    val lifecycleOwner = LocalLifecycleOwner.current
    val seconds by produceState(
        initialValue = ((System.currentTimeMillis() / 1_000) - readyAt).coerceAtLeast(0),
        key1 = readyAt,
        key2 = lifecycleOwner,
    ) {
        lifecycleOwner.lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            while (true) {
                value = ((System.currentTimeMillis() / 1_000) - readyAt).coerceAtLeast(0)
                delay(1_000)
            }
        }
    }
    return stringResource(R.string.dashboard_service_up, formatUptime(seconds))
}
