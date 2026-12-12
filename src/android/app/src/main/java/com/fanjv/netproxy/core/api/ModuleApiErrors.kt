package com.fanjv.netproxy.core.api

/** 模块本地 HTTP API 与配置事务共用的稳定错误码常量。 */
internal object ModuleApiErrors {
    const val CONFIG_CONFLICT = "config.conflict"
    const val INBOUND_NOT_CONFIRMED = "inbound.not_confirmed"
    const val INBOUND_RESTART_REQUIRED = "inbound.restart_required"
    const val API_UNAUTHORIZED = "api.unauthorized"
    const val API_CONNECTION_FAILED = "api.connection_failed"
    const val API_DISCONNECTED = "api.disconnected"
    const val API_INVALID_RESPONSE = "api.invalid_response"
}
