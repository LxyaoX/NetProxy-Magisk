package com.fanjv.netproxy.feature.logs.presentation

import androidx.compose.runtime.Immutable
import com.fanjv.netproxy.feature.logs.data.LogItem
import com.fanjv.netproxy.feature.logs.data.LogType

@Immutable
internal data class LogContent(
    val entries: List<LogItem> = emptyList(),
    val loading: Boolean = true,
    val error: String = "",
    /** 当前已请求的行数；用于判断是否还能继续加载更多。 */
    val lines: Int = 200,
)

@Immutable
internal data class LogsUiState(
    val service: LogContent = LogContent(),
    val kernel: LogContent = LogContent(),
) {
    operator fun get(type: LogType): LogContent = if (type == LogType.SERVICE) service else kernel
    fun with(type: LogType, content: LogContent): LogsUiState =
        if (type == LogType.SERVICE) copy(service = content) else copy(kernel = content)
}
