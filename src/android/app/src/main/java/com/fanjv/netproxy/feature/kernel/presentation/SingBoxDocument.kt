package com.fanjv.netproxy.feature.kernel.presentation

/** sing-box 配置工作台中的文件分类。 */
/** 判断文档标识是否属于入站配置（总配置或分区）。 */
internal fun String.isInboundDocumentId(): Boolean = this == "inbound" || startsWith("inbound/")

enum class SingBoxDocumentCategory {
    Config,
    Inbound,
    LocalRule,
    Runtime,
}

/** 允许由管理器读取的 sing-box 配置文档。 */
data class SingBoxDocument(
    val id: String,
    val filename: String,
    val category: SingBoxDocumentCategory,
    val editable: Boolean,
    val section: String = "",
)

/** sing-box 配置文件保存结果。 */
data class SingBoxDocumentSaveResult(
    val success: Boolean,
    val errorMessage: String? = null,
    val restored: Boolean = false,
    val revision: String = "",
    val errorCode: String = "",
)
