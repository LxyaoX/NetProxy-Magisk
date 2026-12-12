package com.fanjv.netproxy.core.ui

import androidx.annotation.StringRes
import com.fanjv.netproxy.R
import com.fanjv.netproxy.core.api.ModuleApiErrors
import kotlinx.coroutines.CancellationException

/** 将业务异常转为界面文案，同时保持协程取消语义。 */
internal fun Throwable.userMessage(): String {
    if (this is CancellationException) throw this
    return message?.takeIf(String::isNotBlank) ?: "操作失败，请稍后重试"
}

/** 捕获非协程取消异常，避免 runCatching 意外吞掉 CancellationException。 */
internal inline fun <T> runSuspendCatching(block: () -> T): Result<T> = try {
    Result.success(block())
} catch (error: CancellationException) {
    throw error
} catch (error: Throwable) {
    Result.failure(error)
}

/** 将入站与配置冲突错误码映射为统一提示文案资源。 */
@StringRes
internal fun inboundErrorMessageRes(errorCode: String?): Int? = when (errorCode) {
    ModuleApiErrors.CONFIG_CONFLICT -> R.string.inbound_conflict
    ModuleApiErrors.INBOUND_NOT_CONFIRMED -> R.string.inbound_apply_unconfirmed
    ModuleApiErrors.INBOUND_RESTART_REQUIRED -> R.string.inbound_restart_required
    else -> null
}
