package com.fanjv.netproxy.feature.inbound.presentation

import com.fanjv.netproxy.core.api.*

import com.fanjv.netproxy.core.config.*
import com.fanjv.netproxy.core.module.ServiceRepository
import com.fanjv.netproxy.feature.inbound.data.InboundRepository
import com.fanjv.netproxy.feature.inbound.data.textAt
import com.fanjv.netproxy.feature.inbound.data.listAt
import com.fanjv.netproxy.feature.inbound.data.objectAt
import com.fanjv.netproxy.feature.inbound.data.stringArray
import com.fanjv.netproxy.feature.inbound.data.withFields
import com.fanjv.netproxy.feature.settings.data.ConfigRepository
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Job
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.jsonObject
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.CopyOnWriteArrayList

class InboundViewModelTest {
    @get:Rule val folder = TemporaryFolder()
    private val calls = CopyOnWriteArrayList<ApiTestRequest>()
    private var rootPolicy = "default"
    private var running = true
    private var failure: String? = null
    private var readFailure: String? = null
    private var statusFailure: String? = null
    private var restartFailure: String? = null
    private var diagnosticFailure: String? = null
    private var onApply: () -> Unit = {}
    private var activeConfirmed = true
    private var ebpf = """{"type":"ebpf","tag":"netproxy-in","local":{"enabled":true,"dns_mode":"respect_policy","bypass_port":[853]},"shared":{"enabled":false},"udp_timeout":"3m"}"""
    private var revision = 1
    private val partitionWrites = mutableMapOf<String, Int>()
    private fun configRevision(target: String) = "$target-$revision-${partitionWrites[target] ?: 0}"
    private var choicesGate: CountDownLatch? = null
    private val choicesEntered = CompletableDeferred<Unit>()
    private var choicesFailure = false

    private fun output(data: String) = apiSuccess(data)
    private fun viewModel(scope: CoroutineScope, saveScope: CoroutineScope = scope,
        onSaveFailure: (String) -> Unit = {}): InboundViewModel {
        val client = ModuleApiClient(transport = TestApiTransport { args ->
            calls += args
            when {
                args.path == "/service" -> {
                    if (statusFailure != null) throw ModuleApiException(statusFailure!!, "status failed")
                    output("""{"state":"${if (running) "ready" else "stopped"}","configured_backend":"ebpf","active_backend":${if (running && activeConfirmed) "\"ebpf\"" else "null"}}""")
                }
                args.path == "/service/restart" -> {
                    if (restartFailure != null) throw ModuleApiException(restartFailure!!, "restart failed")
                    output("{}")
                }
                args.path == "/diagnostics/ebpf" -> {
                    val content = "结论: ${diagnosticFailure ?: "eBPF 能力预检通过"}"
                    val data = JsonObject(mapOf("content" to JsonPrimitive(content), "report" to JsonObject(emptyMap())))
                    if (diagnosticFailure != null) throw ModuleApiException("ebpf.unsupported", "预检未通过", data)
                    output(data.toString())
                }
                args.path == "/config" && args.method == "GET" -> {
                    if (args.target == "singbox/config.json") {
                        choicesGate?.let {
                            choicesEntered.complete(Unit)
                            check(it.await(5, TimeUnit.SECONDS))
                        }
                        if (choicesFailure) throw ModuleApiException("config.read_failed", "choices failed")
                    }
                    if (readFailure != null && args.target.startsWith("inbound/")) throw ModuleApiException(readFailure!!, "read failed")
                    val content = when (args.target) {
                        "inbound/backend" -> """{"backend":"ebpf"}"""
                        "inbound/root_policy" -> """{"root_policy":"$rootPolicy"}"""
                        "inbound/ebpf" -> """{"ebpf":$ebpf}"""
                        "singbox/config.json" -> """{"route":{"rule_set":[{"tag":"private"}]}}"""
                        else -> error("非预期配置目标")
                    }
                    output(JsonObject(mapOf("content" to JsonPrimitive(content), "revision" to JsonPrimitive(configRevision(args.target)))).toString())
                }
                args.path == "/config" && args.method == "PUT" -> {
                    onApply()
                    if (failure != null || args.text("revision") != configRevision(args.target)) ModuleHttpResponse(409, """{"schema":1,"ok":false,"code":"${failure ?: "config.conflict"}","message":"failed"}""")
                    else {
                        val content = kotlinx.serialization.json.Json.parseToJsonElement(args.text("content")) as JsonObject
                        when (args.target) {
                            "inbound/root_policy" -> rootPolicy = (content.getValue("root_policy") as JsonPrimitive).content
                            "inbound/ebpf" -> ebpf = content.getValue("ebpf").toString()
                            else -> error("非预期写入目标")
                        }
                        partitionWrites[args.target] = (partitionWrites[args.target] ?: 0) + 1
                        output("""{"revision":"${configRevision(args.target)}"}""")
                    }
                }
                else -> error("非预期命令")
            }
        })
        val writes = ConfigurationWrites(saveScope) { onSaveFailure(it.message.orEmpty()) }
        return InboundViewModel(InboundRepository(ConfigRepository(client,
            awaitPendingWrites = writes::await), ServiceRepository(client)), scope, writes)
    }

    private suspend fun InboundViewModel.loaded() = withTimeout(5_000) { state.first { it.snapshot != null && !it.isLoading } }
    private suspend fun InboundViewModel.idle() {
        flush()
        withTimeout(5_000) { state.first { !it.isSaving } }
    }

    @Test fun ebpfDataPlanesAndAdvancedOptionShareOneRevisionedDraft() = runBlocking {
        ebpf = """{"type":"ebpf","tag":"netproxy-in","local":{"enabled":true,"data_plane":"cgroup","cgroup_path":"/sys/fs/cgroup","dns_mode":"respect_policy","bypass_port":[853],"include_uid":[0,10001],"include_package":["org.example.app"]},"shared":{"enabled":false},"udp_timeout":"3m"}"""
        val vm = viewModel(this)
        vm.refresh(); vm.loaded()
        val original = vm.state.value.native
        val savedRevision = configRevision("inbound/ebpf")
        calls.clear()
        vm.setEbpfDataPlane("local", "socket_assign")
        vm.setEbpfDataPlane("shared", "packet_rewrite")
        vm.setField("shared.default_interface", JsonPrimitive(true))
        assertTrue(calls.none { it.method == "PUT" })
        vm.idle()
        val saved = kotlinx.serialization.json.Json.parseToJsonElement(ebpf).jsonObject
        assertEquals(original.objectAt("local").withFields("cgroup_path" to null, "data_plane" to JsonPrimitive("socket_assign")), saved.objectAt("local"))
        assertFalse(saved.objectAt("local").containsKey("cgroup_path"))
        assertEquals("socket_assign", saved.objectAt("local").textAt("data_plane"))
        assertEquals("packet_rewrite", saved.objectAt("shared").textAt("data_plane"))
        assertEquals(JsonPrimitive(true), saved.objectAt("shared")["default_interface"])
        assertEquals(original.objectAt("shared")["enabled"], saved.objectAt("shared")["enabled"])
        assertEquals("default", rootPolicy)
        val write = calls.single { it.method == "PUT" }
        assertEquals("inbound/ebpf", write.target)
        assertEquals(savedRevision, write.text("revision"))
        assertEquals(setOf("ebpf"), kotlinx.serialization.json.Json.parseToJsonElement(write.text("content")).jsonObject.keys)
    }

    @Test fun ebpfDataPlaneTcIsNotAcceptedOrSilentlyConverted() = runBlocking {
        ebpf = """{"type":"ebpf","tag":"netproxy-in","local":{"enabled":true,"data_plane":"tc"},"shared":{"enabled":false}}"""
        val previous = ebpf
        val vm = viewModel(this)
        vm.refresh(); vm.loaded()
        calls.clear()
        vm.setEbpfDataPlane("local", "tc")
        assertTrue(vm.state.value.error.isNotBlank())
        assertFalse(vm.state.value.hasPendingChanges)
        vm.idle()
        assertEquals(previous, ebpf)
        assertEquals("tc", vm.state.value.native.objectAt("local").textAt("data_plane"))
        assertTrue(calls.none { it.method == "PUT" })
    }

    @Test fun rootPolicyCommitsPendingParametersAndKeepsNativePartition() = runBlocking {
        val vm = viewModel(this)
        vm.refresh(); vm.loaded()
        assertEquals("default", vm.state.value.snapshot!!.rootPolicy)
        vm.setField("udp_timeout", JsonPrimitive("5m"))
        vm.setRootPolicy("exclude"); vm.idle()
        assertEquals(listOf("inbound/ebpf", "inbound/root_policy"),
            calls.filter { it.path == "/config" && it.method == "PUT" }.map { it.target })
        assertEquals("exclude", vm.state.value.snapshot!!.rootPolicy)
        assertEquals("ebpf", vm.state.value.backend)
        assertFalse(vm.state.value.hasPendingChanges)
        vm.setRootPolicy("exclude"); vm.idle()
        assertEquals(2, calls.count { it.path == "/config" && it.method == "PUT" })
        assertTrue(ebpf.contains("5m"))
    }

    @Test fun rootPolicyFailureKeepsConfirmedValueAndReviewableCandidate() = runBlocking {
        val vm = viewModel(this)
        vm.refresh(); vm.loaded()
        failure = "config.conflict"
        vm.setRootPolicy("include")
        withTimeout(5_000) { vm.state.first { it.requiresReload && !it.isSaving } }
        assertEquals("default", vm.state.value.snapshot!!.rootPolicy)
        assertEquals("config.conflict", vm.state.value.errorCode)
        val draft = vm.state.value.draftForReview()!!
        assertEquals("root_policy", draft.partition)
        assertEquals("include", kotlinx.serialization.json.Json.parseToJsonElement(draft.snapshot.content).jsonObject.textAt("root_policy"))
        vm.setRootPolicy("exclude")
        assertEquals(1, calls.count { it.path == "/config" && it.method == "PUT" })
    }

    @Test fun confirmedRootPolicySurvivesPageScopeDisposal() = runBlocking {
        val pageScope = CoroutineScope(coroutineContext + Job())
        val vm = viewModel(pageScope, saveScope = this)
        try {
            vm.refresh(); vm.loaded()
            vm.setRootPolicy("include"); pageScope.cancel()
            withTimeout(5_000) { vm.state.first { !it.isSaving && it.snapshot!!.rootPolicy == "include" } }
            assertEquals(1, calls.count { it.path == "/config" && it.method == "PUT" })
        } finally { pageScope.cancel() }
    }

    @Test fun nativeCommitSurvivesPageScopeAndReportsFailure() = runBlocking {
        val pageScope = CoroutineScope(coroutineContext + Job())
        val errors = mutableListOf<String>()
        val vm = viewModel(pageScope, saveScope = this, onSaveFailure = errors::add)
        try {
            vm.refresh(); vm.loaded()
            vm.setField("udp_timeout", JsonPrimitive("5m"))
            failure = "config.conflict"
            vm.requestFlush(); pageScope.cancel()
            withTimeout(5_000) { vm.state.first { it.requiresReload && !it.isSaving } }
            assertEquals(listOf("failed"), errors)
            assertEquals("5m", vm.state.value.native.textAt("udp_timeout"))
            assertTrue(vm.state.value.hasPendingChanges)
            assertEquals(1, calls.count { it.path == "/config" && it.method == "PUT" })
            vm.requestFlush()
            assertEquals(1, calls.count { it.path == "/config" && it.method == "PUT" })
        } finally { pageScope.cancel() }
    }

    @Test fun nativeEditsMergeOnLeaveAndReturningToOriginalDoesNotWrite() = runBlocking {
        val vm = viewModel(this)
        vm.refresh(); vm.loaded()
        vm.setField("udp_timeout", JsonPrimitive("5m"))
        vm.setField("local.dns_mode", JsonPrimitive("off"))
        vm.refresh()
        assertEquals("5m", vm.state.value.native.textAt("udp_timeout"))
        assertTrue(vm.state.value.hasPendingChanges)
        assertFalse(calls.any { it.path == "/config" && it.method == "PUT" })
        assertTrue(vm.flush())
        assertEquals(1, calls.count { it.path == "/config" && it.method == "PUT" })
        vm.setField("udp_timeout", JsonPrimitive("3m"))
        vm.setField("udp_timeout", JsonPrimitive("5m"))
        assertFalse(vm.state.value.hasPendingChanges)
        assertTrue(vm.flush())
        assertEquals(1, calls.count { it.path == "/config" && it.method == "PUT" })
    }

    @Test fun restartCompletesItsDraftAndConfirmationAfterPageDisposal() = runBlocking {
        val pageScope = CoroutineScope(coroutineContext + Job())
        val vm = viewModel(pageScope, saveScope = this)
        try {
            vm.refresh(); vm.loaded()
            vm.setField("udp_timeout", JsonPrimitive("5m"))
            vm.restart(); pageScope.cancel()
            withTimeout(5_000) { vm.state.first { !it.isSaving } }
            assertTrue(ebpf.contains("5m"))
            assertFalse(vm.state.value.hasPendingChanges)
            assertFalse(vm.state.value.requiresReload)
            assertEquals("ready", vm.state.value.snapshot!!.status!!.state)
            assertEquals(1, calls.count { it.path == "/service/restart" })
        } finally { pageScope.cancel() }
    }

    @Test fun queuedSaveDoesNotIncludeEditsMadeAfterItsTrigger() = runBlocking {
        val vm = viewModel(this)
        vm.refresh(); vm.loaded()
        vm.setField("udp_timeout", JsonPrimitive("5m"))
        vm.requestFlush()
        vm.setField("local.dns_mode", JsonPrimitive("off"))
        withTimeout(5_000) { vm.state.first { !it.isSaving } }
        assertTrue(ebpf.contains("respect_policy"))
        assertEquals("off", vm.state.value.native.objectAt("local").textAt("dns_mode"))
        assertTrue(vm.state.value.hasPendingChanges)
        assertTrue(vm.flush())
        assertTrue(ebpf.contains("off"))
        assertEquals(2, calls.count { it.path == "/config" && it.method == "PUT" })
    }

    @Test fun failedSaveAfterRevertingDraftStillBlocksNavigationAndAutomaticRefresh() = runBlocking {
        val vm = viewModel(this)
        vm.refresh(); vm.loaded()
        val originalRevision = vm.state.value.snapshot!!.partitions.getValue("ebpf").revision
        failure = "config.conflict"
        onApply = { vm.setField("udp_timeout", JsonPrimitive("3m")) }
        vm.setField("udp_timeout", JsonPrimitive("5m"))
        assertFalse(vm.flush())
        assertNull(vm.state.value.draft)
        assertFalse(vm.state.value.canReviewDraft)
        assertTrue(vm.state.value.requiresReload)
        val reads = calls.count { it.path == "/config" && it.method == "GET" }
        vm.refresh()
        assertEquals(reads, calls.count { it.path == "/config" && it.method == "GET" })
        assertEquals(originalRevision, vm.state.value.snapshot!!.partitions.getValue("ebpf").revision)
        failure = null
        vm.discardAndReload(); vm.loaded()
        assertFalse(vm.state.value.requiresReload)
    }

    @Test fun failedFlushPreventsRestartAndRetainsLatestDraft() = runBlocking {
        val vm = viewModel(this)
        vm.refresh(); vm.loaded()
        vm.setField("udp_timeout", JsonPrimitive("5m"))
        failure = "config.conflict"
        vm.restart(); vm.idle()
        assertFalse(vm.flush())
        assertTrue(vm.state.value.requiresReload)
        assertTrue(vm.state.value.draftForReview()!!.snapshot.content.contains("5m"))
        assertFalse(calls.any { it.path == "/service/restart" })
        assertEquals(1, calls.count { it.path == "/config" && it.method == "PUT" })
    }

    @Test fun revertingDuringSaveIsAppliedAfterConfirmationWithoutFlicker() = runBlocking {
        val vm = viewModel(this)
        vm.refresh(); vm.loaded()
        onApply = {
            if (calls.count { it.path == "/config" && it.method == "PUT" } == 1) {
                vm.setField("udp_timeout", JsonPrimitive("3m"))
                assertEquals("3m", vm.state.value.native.textAt("udp_timeout"))
            }
        }
        vm.setField("udp_timeout", JsonPrimitive("5m"))
        assertTrue(vm.flush())
        assertEquals("3m", vm.state.value.native.textAt("udp_timeout"))
        assertTrue(ebpf.contains("3m"))
        assertEquals(2, calls.count { it.path == "/config" && it.method == "PUT" })
    }

    @Test fun backgroundSaveKeepsLaterForegroundEditsUntilNextLeave() = runBlocking {
        val vm = viewModel(this)
        vm.refresh(); vm.loaded()
        onApply = {
            if (calls.count { it.path == "/config" && it.method == "PUT" } == 1) {
                vm.setField("local.dns_mode", JsonPrimitive("off"))
            }
        }
        vm.setField("udp_timeout", JsonPrimitive("5m")); vm.requestFlush()
        withTimeout(5_000) { vm.state.first { !it.isSaving } }
        assertEquals(1, calls.count { it.path == "/config" && it.method == "PUT" })
        assertTrue(ebpf.contains("respect_policy"))
        assertTrue(vm.state.value.hasPendingChanges)
        assertTrue(vm.flush())
        assertTrue(ebpf.contains("off"))
        assertEquals(2, calls.count { it.path == "/config" && it.method == "PUT" })
    }

    @Test fun diagnosticsUseReadableContentWithoutChangingService() = runBlocking {
        val vm = viewModel(this)
        vm.refresh()
        vm.loaded()
        calls.clear()
        vm.diagnose()
        withTimeout(5_000) { vm.state.first { it.diagnostic != null } }
        assertEquals("结论: eBPF 能力预检通过", vm.state.value.diagnostic)
        assertEquals(listOf("/diagnostics/ebpf"), calls.map { it.path })
        assertEquals("ebpf", vm.state.value.backend)
        assertFalse(vm.state.value.isDiagnosing)
        vm.dismissDiagnostic()
        assertNull(vm.state.value.diagnostic)
    }

    @Test fun failedDiagnosticsShowTheReadableReportInsteadOfJsonOrGenericError() = runBlocking {
        diagnosticFailure = "部分必要检查无法确认"
        val vm = viewModel(this)
        vm.diagnose()
        withTimeout(5_000) { vm.state.first { it.diagnostic != null } }
        assertEquals("结论: 部分必要检查无法确认", vm.state.value.diagnostic)
        assertFalse(vm.state.value.isDiagnosing)
        assertEquals(listOf("/diagnostics/ebpf"), calls.map { it.path })
    }

    @Test fun initialLoadPublishesTheFormAndChoicesTogether() = runBlocking {
        choicesGate = CountDownLatch(1)
        val vm = viewModel(this)
        assertTrue(vm.state.value.isInitialLoading)
        vm.refresh()
        withTimeout(5_000) { choicesEntered.await() }
        assertTrue(vm.state.value.isInitialLoading)
        assertNull(vm.state.value.snapshot)
        choicesGate!!.countDown()
        vm.loaded()
        assertFalse(vm.state.value.isInitialLoading)
        assertEquals(listOf("private"), vm.state.value.choices.ruleSets)
        assertTrue(vm.state.value.editable)
    }

    @Test fun refreshKeepsThePreviousFormUntilAllReadsFinish() = runBlocking {
        val vm = viewModel(this)
        vm.refresh()
        vm.loaded()
        val original = vm.state.value.snapshot
        choicesGate = CountDownLatch(1)
        ebpf = ebpf.replace("3m", "9m")
        vm.refresh()
        withTimeout(5_000) { choicesEntered.await() }
        assertFalse(vm.state.value.isInitialLoading)
        assertEquals(original, vm.state.value.snapshot)
        assertTrue(vm.state.value.editable)
        choicesGate!!.countDown()
        vm.loaded()
        assertEquals("9m", vm.state.value.native.textAt("udp_timeout"))
        assertTrue(vm.state.value.editable)
    }

    @Test fun savingCancelsAnOlderRefreshWithoutReplacingTheNewRevision() = runBlocking {
        val vm = viewModel(this)
        vm.refresh()
        vm.loaded()
        choicesGate = CountDownLatch(1)
        vm.refresh()
        withTimeout(5_000) { choicesEntered.await() }
        assertTrue(vm.state.value.hasConfiguration)
        val refresh = coroutineContext[Job]!!.children.single()
        vm.setField("local.dns_mode", JsonPrimitive("off"))
        vm.idle()
        val saved = vm.state.value.snapshot
        assertFalse(vm.state.value.isLoading)
        assertEquals("off", vm.state.value.native.getValue("local").jsonObject.textAt("dns_mode"))
        choicesGate!!.countDown()
        withTimeout(5_000) { refresh.join() }
        assertEquals(saved, vm.state.value.snapshot)
    }

    @Test fun applyingKeepsNewDraftVisibleAndClearsProgress() = runBlocking {
        val vm = viewModel(this)
        vm.refresh()
        vm.loaded()
        onApply = {
            assertTrue(vm.state.value.isSaving)
            assertEquals("ebpf", vm.state.value.applyingField)
            assertTrue(vm.state.value.hasConfiguration)
            assertTrue(vm.state.value.editable)
            if (calls.count { it.path == "/config" && it.method == "PUT" } == 1) {
                vm.setField("local.dns_mode", JsonPrimitive("hijack"))
            }
        }
        vm.setField("local.dns_mode", JsonPrimitive("off"))
        vm.idle()
        assertNull(vm.state.value.applyingField)
        assertEquals(2, calls.count { it.path == "/config" && it.method == "PUT" })
        assertEquals("hijack", vm.state.value.native.getValue("local").jsonObject.textAt("dns_mode"))
        assertTrue(vm.state.value.hasConfiguration)
        assertTrue(vm.state.value.editable)
    }

    @Test fun choicesFailureDoesNotPreventDisplayingLoadedConfiguration() = runBlocking {
        choicesFailure = true
        val vm = viewModel(this)
        vm.refresh()
        vm.loaded()
        assertFalse(vm.state.value.isInitialLoading)
        assertTrue(vm.state.value.choicesError)
        assertTrue(vm.state.value.editable)
    }

    @Test fun firstLoadFailureShowsRetryRatherThanAnEndlessSpinner() = runBlocking {
        readFailure = "config.read_failed"
        val vm = viewModel(this)
        vm.refresh()
        withTimeout(5_000) { vm.state.first { !it.isLoading } }
        assertNull(vm.state.value.snapshot)
        assertFalse(vm.state.value.isInitialLoading)
        assertTrue(vm.state.value.requiresReload)
        assertFalse(vm.state.value.editable)
        readFailure = null
        vm.refresh()
        vm.loaded()
        assertTrue(vm.state.value.editable)
    }

    @Test fun conflictDoesNotOverwriteOrRetryAndReloadUnblocks() = runBlocking {
        val vm = viewModel(this)
        vm.refresh()
        vm.loaded()
        val oldContent = ebpf
        failure = "config.conflict"
        vm.setField("local.dns_mode", JsonPrimitive("off"))
        vm.idle()
        assertEquals(oldContent, ebpf)
        assertTrue(vm.state.value.requiresReload)
        assertEquals(1, calls.count { it.path == "/config" && it.method == "PUT" })
        vm.setField("local.dns_mode", JsonPrimitive("hijack"))
        assertEquals(1, calls.count { it.path == "/config" && it.method == "PUT" })
        failure = null
        vm.discardAndReload()
        withTimeout(5_000) { vm.state.first { !it.isLoading && !it.requiresReload } }
        vm.setField("local.dns_mode", JsonPrimitive("off"))
        vm.idle()
        assertFalse(vm.state.value.requiresReload)
        val native = kotlinx.serialization.json.Json.parseToJsonElement(ebpf) as JsonObject
        assertEquals("3m", native.textAt("udp_timeout"))
        assertEquals("off", (native.getValue("local") as JsonObject).textAt("dns_mode"))
        assertEquals("""[853]""", (native.getValue("local") as JsonObject)["bypass_port"].toString())
    }

    @Test fun absentActiveBackendIsAnErrorNotSavedSuccess() = runBlocking {
        val vm = viewModel(this)
        vm.refresh()
        vm.loaded()
        activeConfirmed = false
        vm.setField("local.dns_mode", JsonPrimitive("off"))
        vm.idle()
        assertTrue(vm.state.value.requiresReload)
        assertTrue(vm.state.value.error.isNotBlank())
        assertEquals("inbound.not_confirmed", vm.state.value.errorCode)
        assertNull(vm.state.value.snapshot!!.status)
        assertNotNull(vm.state.value.draftForReview())
    }

    @Test fun fieldDraftCannotBorrowNewRevisionAfterRefresh() = runBlocking {
        val vm = viewModel(this)
        vm.refresh()
        vm.loaded()
        val draftRevision = vm.state.value.snapshot!!.partitions.getValue("ebpf").revision
        revision++
        ebpf = ebpf.replace("respect_policy", "hijack")
        vm.refresh()
        vm.loaded()
        vm.setField("local.dns_mode", JsonPrimitive("off"), "ebpf", draftRevision)
        vm.idle()
        assertTrue(vm.state.value.requiresReload)
        assertEquals("config.conflict", vm.state.value.errorCode)
        assertTrue(ebpf.contains("hijack"))
        assertFalse(ebpf.contains("off"))
    }

    @Test fun failedFieldSaveWithUnreadableStatusKeepsCandidateUntilExplicitDiscard() = runBlocking {
        val vm = viewModel(this)
        vm.refresh()
        vm.loaded()
        val original = ebpf
        val originalRevision = vm.state.value.snapshot!!.partitions.getValue("ebpf").revision
        failure = "inbound.reload_failed"
        onApply = { running = false; statusFailure = "service.status_failed" }
        vm.setField("local.dns_mode", JsonPrimitive("off"))
        vm.idle()

        assertNull(vm.state.value.snapshot!!.status)
        assertFalse(vm.state.value.editable)
        assertTrue(vm.state.value.requiresReload)
        assertEquals(original, ebpf)
        val draft = vm.state.value.draftForReview()!!
        assertEquals("ebpf", draft.partition)
        assertEquals(originalRevision, draft.snapshot.revision)
        val native = kotlinx.serialization.json.Json.parseToJsonElement(draft.snapshot.content).jsonObject.getValue("ebpf").jsonObject
        assertEquals("off", native.getValue("local").jsonObject.textAt("dns_mode"))
        assertEquals("3m", native.textAt("udp_timeout"))

        vm.discardDraft()
        assertNull(vm.state.value.failedDraft)
        assertNull(vm.state.value.snapshot!!.status)
        assertTrue(vm.state.value.requiresReload)
        assertEquals(1, calls.count { it.path == "/config" && it.method == "PUT" })
    }

    @Test fun manualRefreshFailureDoesNotReuseReadySnapshot() = runBlocking {
        val vm = viewModel(this)
        vm.refresh()
        vm.loaded()
        assertEquals("ready", vm.state.value.snapshot!!.status!!.state)
        readFailure = "config.read_failed"
        vm.refresh()
        vm.loaded()
        assertNull(vm.state.value.snapshot!!.status)
        assertTrue(vm.state.value.requiresReload)
        assertFalse(vm.state.value.editable)
        assertFalse(calls.any { it.path == "/config" && it.method == "PUT" })
    }

    @Test fun failedRestartDoesNotReuseReadySnapshot() = runBlocking {
        val vm = viewModel(this)
        vm.refresh()
        vm.loaded()
        restartFailure = "service.start_failed"
        vm.restart()
        vm.idle()
        assertNull(vm.state.value.snapshot!!.status)
        assertTrue(vm.state.value.requiresReload)
        assertFalse(vm.state.value.editable)
        assertNull(vm.state.value.failedDraft)
        assertEquals("restart failed", vm.state.value.error)
        assertEquals(1, calls.count { it.path == "/service/restart" })
    }

    @Test fun arrayTokenEditsPreserveOtherFieldsAndWriteWholeList() = runBlocking {
        running = false
        val vm = viewModel(this)
        vm.refresh()
        vm.loaded()
        val tags = InboundListInput(emptyList()).withText("corp,lan\nprivate").withSelection("more，rules", true).entries()
        onApply = { assertEquals("ebpf", vm.state.value.applyingField) }
        vm.setField("local.bypass_rule_set", stringArray(tags))
        val selected = vm.state.value.native
        assertEquals(tags, selected.objectAt("local").listAt("bypass_rule_set"))
        vm.setField("local.dns_mode", JsonPrimitive("off"))
        vm.idle()
        val updated = kotlinx.serialization.json.Json.parseToJsonElement(ebpf).jsonObject
        assertEquals(tags, updated.objectAt("local").listAt("bypass_rule_set"))
        assertEquals("off", updated.objectAt("local").textAt("dns_mode"))
        assertEquals(selected.objectAt("local").getValue("bypass_port"), updated.objectAt("local").getValue("bypass_port"))
        assertEquals("stopped", vm.state.value.snapshot!!.status!!.state)
        assertEquals(1, calls.count { it.path == "/config" && it.method == "PUT" })
    }

    @Test fun multiFieldEditsTrackTheirVisibleSettingAndClearProgress() = runBlocking {
        running = false
        val vm = viewModel(this)
        vm.refresh()
        vm.loaded()
        onApply = { assertEquals("ebpf", vm.state.value.applyingField) }
        vm.setDataPaths("both")
        vm.idle()
        assertNull(vm.state.value.applyingField)

        onApply = { assertEquals("root_policy", vm.state.value.applyingField) }
        vm.setRootPolicy("include")
        vm.idle()
        assertNull(vm.state.value.applyingField)
        assertEquals("include", vm.state.value.snapshot!!.rootPolicy)
    }
}
