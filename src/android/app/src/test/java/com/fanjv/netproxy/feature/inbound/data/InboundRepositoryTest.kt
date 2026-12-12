package com.fanjv.netproxy.feature.inbound.data

import com.fanjv.netproxy.core.api.*

import com.fanjv.netproxy.core.module.ServiceRepository
import com.fanjv.netproxy.core.module.ServiceStatusSnapshot
import com.fanjv.netproxy.feature.settings.data.ConfigRepository
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

/** 入站分区读取与写入的接口契约。 */
class InboundRepositoryTest {
    @get:Rule val folder = TemporaryFolder()

    private fun output(data: String) = ModuleHttpResponse(200, """{"schema":1,"ok":true,"code":"test","message":"","data":$data}""")
    private fun snapshot(content: String, revision: String) = output(JsonObject(mapOf(
        "content" to JsonPrimitive(content), "revision" to JsonPrimitive(revision)
    )).toString())
    private fun status(state: String, configured: String, active: String?) =
        output("""{"state":"$state","configured_backend":"$configured","active_backend":${active?.let { "\"$it\"" } ?: "null"}}""")
    private fun repository(handler: suspend (ApiTestRequest) -> ModuleHttpResponse): InboundRepository {
        val client = ModuleApiClient(transport = TestApiTransport(handler))
        return InboundRepository(ConfigRepository(client), ServiceRepository(client))
    }

    @Test fun loadUsesOnlyNewPartitionsAndDistinctRevisions() = runBlocking {
        val calls = java.util.concurrent.CopyOnWriteArrayList<ApiTestRequest>()
        val repo = repository { args ->
            calls += args
            if (args.path == "/service") status("stopped", "ebpf", null)
            else {
                val key = args.target.substringAfter('/')
                snapshot(when (key) {
                    "backend" -> """{"backend":"ebpf"}"""
                    "root_policy" -> """{"root_policy":"default"}"""
                    else -> """{"$key":{"type":"$key","tag":"netproxy-in"}}"""
                }, "$key-revision")
            }
        }
        val loaded = repo.load()
        assertEquals("ebpf", loaded.backend)
        assertEquals("default", loaded.rootPolicy)
        assertEquals(setOf("ebpf"), loaded.native.keys)
        assertNull(loaded.status!!.activeBackend)
        assertEquals("ebpf-revision", loaded.partitions.getValue("ebpf").revision)
        assertEquals(listOf("inbound/backend", "inbound/root_policy", "inbound/ebpf").sorted(),
            calls.filter { it.path == "/config" }.map { it.target }.sorted())
        assertEquals(1, calls.count { it.path == "/service" })
    }

    @Test fun choicesExpandEveryListableRuleSetTagAndKeepTokensIntact() = runBlocking {
        val calls = mutableListOf<ApiTestRequest>()
        val repo = repository { args ->
            calls += args
            snapshot("""{"route":{"rule_set":[
                {"tag":"private"},
                {"tag":["corp,lan","two","private"]},
                {"tag":["three"," full width，tag "]}
            ]}}""", "main-revision")
        }
        assertEquals(listOf("private", "corp,lan", "two", "three", " full width，tag "), repo.choices().ruleSets)
        assertEquals(listOf("singbox/config.json"), calls.map { it.target })
    }

    @Test fun conflictsAndNativeFailuresAreNotRetried() = runBlocking {
        for (code in listOf("config.conflict", "ebpf.start_failed", "inbound.restart_required")) {
            var writes = 0
            val repo = repository { args ->
                if (args.path == "/service") status("ready", "ebpf", "ebpf")
                else {
                    writes++
                    ModuleHttpResponse(500, """{"schema":1,"ok":false,"code":"$code","message":"failed"}""")
                }
            }
            try {
                repo.apply("inbound/ebpf", """{"ebpf":{"type":"ebpf","tag":"netproxy-in"}}""", "stale")
                fail("应保留错误")
            } catch (error: ModuleApiException) { assertEquals(code, error.resultCode) }
            assertEquals(1, writes)
            assertTrue(folder.root.listFiles()!!.isEmpty())
        }
    }

    @Test fun configuredAndActiveBackendNeverFallBackToEachOther() {
        val json = kotlinx.serialization.json.Json { ignoreUnknownKeys = true }
        val value = json.decodeFromString<ServiceStatusSnapshot>("""{"state":"ready","configured_backend":"ebpf","active_backend":null}""")
        assertEquals("ebpf", value.configuredBackend)
        assertNull(value.activeBackend)
        val missing = json.decodeFromString<ServiceStatusSnapshot>("""{"state":"ready"}""")
        assertEquals("", missing.configuredBackend)
        assertNull(missing.activeBackend)
    }

    @Test fun stoppedPartitionWriteReadsStatusWithoutInventingRunningState() = runBlocking {
        val calls = mutableListOf<ApiTestRequest>()
        val repo = repository { args ->
            calls += args
            if (args.path == "/service") status("stopped", "ebpf", null)
            else {
                args.assertConfig("PUT", "inbound/ebpf", "ebpf-read")
                output("""{"revision":"ebpf-saved"}""")
            }
        }
        assertEquals("ebpf-saved", repo.apply("inbound/ebpf", """{"ebpf":{"type":"ebpf","tag":"netproxy-in"}}""", "ebpf-read").revision)
        assertEquals(3, calls.size)
        assertEquals("/service", calls.first().path)
        assertEquals("/service", calls.last().path)
        assertFalse(ServiceStatusSnapshot(state = "stopped", configuredBackend = "ebpf", activeBackend = null).mayBeRunning())
    }
}
