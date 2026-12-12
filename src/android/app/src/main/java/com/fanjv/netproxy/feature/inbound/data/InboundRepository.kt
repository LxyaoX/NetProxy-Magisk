package com.fanjv.netproxy.feature.inbound.data

import com.fanjv.netproxy.core.api.ModuleApiException
import com.fanjv.netproxy.core.module.ServiceRepository
import com.fanjv.netproxy.core.module.ServiceStatusSnapshot
import com.fanjv.netproxy.feature.settings.data.ConfigRepository
import com.fanjv.netproxy.feature.settings.model.ConfigSnapshot
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import java.net.NetworkInterface
import java.util.Collections

internal data class InboundSnapshot(
    val backend: String,
    val partitions: Map<String, ConfigSnapshot>,
    val status: ServiceStatusSnapshot?,
    val native: Map<String, JsonObject> = partitions.filterKeys { it == "ebpf" }.mapValues { (key, snapshot) ->
        inboundJson.parseToJsonElement(snapshot.content).jsonObject.objectAt(key)
    }
) {
    val rootPolicy: String = inboundJson.parseToJsonElement(partitions.getValue("root_policy").content).jsonObject.textAt("root_policy")
}

internal data class InboundChoices(val interfaces: List<String>, val ruleSets: List<String>)
internal data class InboundApplyResult(val revision: String, val status: ServiceStatusSnapshot)

internal fun ServiceStatusSnapshot.mayBeRunning(): Boolean =
    state !in setOf("stopped", "failed") || pid != null

internal class InboundRepository(
    private val config: ConfigRepository,
    private val service: ServiceRepository
) {
    suspend fun load(): InboundSnapshot = coroutineScope {
        val partitionDeferred = listOf("backend", "root_policy", "ebpf").map { key ->
            async { key to config.readSnapshot("inbound/$key") }
        }
        val statusDeferred = async { service.status() }
        val partitions = partitionDeferred.awaitAll().toMap()
        val backend = inboundJson.parseToJsonElement(partitions.getValue("backend").content)
            .jsonObject.textAt("backend")
        check(backend == "ebpf")
        val status = statusDeferred.await()
        withContext(Dispatchers.Default) {
            InboundSnapshot(backend, partitions, status).also { check(it.rootPolicy in setOf("default", "include", "exclude")) }
        }
    }

    suspend fun choices(): InboundChoices = coroutineScope {
        val configDeferred = async { config.read("singbox/config.json") }
        val interfacesDeferred = async(Dispatchers.IO) {
            NetworkInterface.getNetworkInterfaces()?.let { Collections.list(it).map { network -> network.name }.sorted() }.orEmpty()
        }
        val main = inboundJson.parseToJsonElement(configDeferred.await()).jsonObject
        val ruleSets = (main.objectAt("route")["rule_set"] as? JsonArray).orEmpty()
            .flatMap { (it as? JsonObject)?.listAt("tag").orEmpty() }.filter(String::isNotEmpty).distinct()
        InboundChoices(interfacesDeferred.await(), ruleSets)
    }

    suspend fun apply(target: String, content: String, revision: String): InboundApplyResult {
        require(revision.isNotBlank())
        val before = service.status()
        val requested = if (target in setOf("inbound", "inbound/backend")) {
            inboundJson.parseToJsonElement(content).jsonObject.textAt("backend")
        } else null
        val result = config.apply(target, content, revision)
        val after = service.status()
        val expected = requested ?: before.configuredBackend
        val selectedPartition = target == "inbound/$expected" || target == "inbound/root_policy"
        if ((requested != null && after.configuredBackend != requested) ||
            ((requested != null || selectedPartition) && before.mayBeRunning() &&
                (after.state != "ready" || after.activeBackend != expected))
        ) {
            throw ModuleApiException("inbound.not_confirmed", "入站应用结果尚未确认，请重新加载")
        }
        return InboundApplyResult(result, after)
    }

    suspend fun status() = service.status()
    suspend fun restart() = service.action("restart")
    suspend fun diagnose() = config.ebpfStatus()
}
