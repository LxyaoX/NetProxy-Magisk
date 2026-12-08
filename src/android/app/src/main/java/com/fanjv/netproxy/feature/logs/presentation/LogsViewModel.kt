package com.fanjv.netproxy.feature.logs.presentation

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.fanjv.netproxy.core.ui.userMessage
import com.fanjv.netproxy.feature.logs.data.LogRepository
import com.fanjv.netproxy.feature.logs.data.LogType
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import java.io.File

/** 通过 netproxyctl 读取、清理并导出脱敏日志。 */
internal class LogsViewModel(
    private val repository: LogRepository,
    scope: CoroutineScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
) : ViewModel(scope) {
    private val _state = MutableStateFlow(LogsUiState())
    val state: StateFlow<LogsUiState> = _state.asStateFlow()
    private val reads = mutableMapOf<LogType, Job>()
    private val revisions = mutableMapOf<LogType, Long>()

    private fun invalidate(type: LogType): Long {
        reads.remove(type)?.cancel()
        val revision = (revisions[type] ?: 0) + 1
        revisions[type] = revision
        return revision
    }

    fun refresh(type: LogType) = load(type, INITIAL_LINES)

    /** 追加一页：只扩大请求行数并保留已加载内容，最多到 MAX_LINES。 */
    fun loadMore(type: LogType) {
        val content = _state.value[type]
        if (content.loading || content.lines >= MAX_LINES) return
        load(type, (content.lines + PAGE_LINES).coerceAtMost(MAX_LINES))
    }

    private fun load(type: LogType, lines: Int) {
        val revision = invalidate(type)
        // 加载更多时保留旧条目，避免列表在请求期间清空跳动。
        _state.update { it.with(type, it[type].copy(loading = true, error = "")) }
        reads[type] = viewModelScope.launch {
            runCatching {
                repository.read(type, lines)
            }.onSuccess { logs ->
                currentCoroutineContext().ensureActive()
                if (revisions[type] != revision) return@onSuccess
                _state.update { it.with(type, LogContent(entries = logs, loading = false, lines = lines)) }
            }.onFailure { error ->
                if (error is CancellationException) throw error
                if (revisions[type] != revision) return@onFailure
                _state.update { it.with(type, it[type].copy(loading = false, error = error.userMessage())) }
            }
        }
    }

    fun clear(type: LogType, onResult: (Boolean) -> Unit = {}) {
        val revision = invalidate(type)
        viewModelScope.launch {
            runCatching { repository.clear(type) }
                .onSuccess {
                    currentCoroutineContext().ensureActive()
                    invalidate(type)
                    _state.update { it.with(type, LogContent(loading = false)) }
                    onResult(true)
                }
                .onFailure { error ->
                    if (error is CancellationException) throw error
                    if (revisions[type] != revision) return@onFailure
                    _state.update { it.with(type, it[type].copy(loading = false)) }
                    onResult(false)
                }
        }
    }

    suspend fun createReport(): File {
        return repository.createReport()
    }

    internal companion object {
        const val INITIAL_LINES = 200
        const val PAGE_LINES = 200
        const val MAX_LINES = 800
    }
}
