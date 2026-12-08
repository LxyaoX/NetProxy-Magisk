package com.fanjv.netproxy.core.module

import kotlinx.coroutines.*
import kotlinx.coroutines.flow.first
import org.junit.Assert.*
import org.junit.Test

class ModuleAccessViewModelTest {
    private fun model(scope: CoroutineScope, query: suspend () -> ModuleAvailability) =
        ModuleAccessViewModel(object : ModuleEnvironment {
            override val totalMemoryBytes = 0L
            override suspend fun availability() = query()
            override suspend fun reconnect(address: String) { query() }
        }, scope, retryDelayMillis = 5, maxRetryDelayMillis = 40)

    @Test fun watchRetriesTransientFailureAndRecoversWithoutUserAction() = runBlocking {
        val scope = CoroutineScope(coroutineContext + SupervisorJob())
        var calls = 0
        try {
            val vm = model(scope) {
                if (++calls == 1) ModuleAvailability(ModuleConnectionState.UNAVAILABLE)
                else ModuleAvailability(ModuleConnectionState.READY)
            }
            vm.watch()
            withTimeout(2_000) { vm.state.first { it?.available == true } }
            assertEquals(2, calls)
            vm.stop()
        } finally { scope.cancel() }
    }

    @Test fun availableModuleIsNotPolledAfterFirstProbe() = runBlocking {
        val scope = CoroutineScope(coroutineContext + SupervisorJob())
        var calls = 0
        try {
            val vm = model(scope) {
                calls++
                ModuleAvailability(ModuleConnectionState.READY)
            }
            vm.watch()
            withTimeout(2_000) { vm.state.first { it?.available == true } }
            delay(200)
            assertEquals(1, calls)
            vm.stop()
        } finally { scope.cancel() }
    }

    @Test fun repeatedWatchKeepsOneProbeLoop() = runBlocking {
        val scope = CoroutineScope(coroutineContext + SupervisorJob())
        val entered = CompletableDeferred<Unit>()
        val release = CompletableDeferred<Unit>()
        var calls = 0
        try {
            val vm = model(scope) {
                calls++
                entered.complete(Unit)
                release.await()
                ModuleAvailability(ModuleConnectionState.READY)
            }
            vm.watch()
            entered.await()
            vm.watch()
            vm.watch()
            assertEquals(1, calls)
            release.complete(Unit)
            withTimeout(2_000) { vm.state.first { it?.available == true } }
            vm.stop()
        } finally { scope.cancel() }
    }

    @Test fun resumeProbePublishesFailureAfterSuccess() = runBlocking {
        val scope = CoroutineScope(coroutineContext + SupervisorJob())
        var fail = false
        try {
            val vm = model(scope) {
                if (fail) error("unavailable") else ModuleAvailability(ModuleConnectionState.READY)
            }
            vm.watch()
            withTimeout(2_000) { vm.state.first { it?.available == true } }
            fail = true
            vm.stop()
            vm.watch()
            withTimeout(2_000) { vm.state.first { it?.available == false } }
            vm.stop()
        } finally { scope.cancel() }
    }

    @Test fun failureRetriesAreBoundedAndStop() = runBlocking {
        val scope = CoroutineScope(coroutineContext + SupervisorJob())
        var calls = 0
        try {
            val vm = model(scope) {
                calls++
                ModuleAvailability(ModuleConnectionState.UNAVAILABLE)
            }
            vm.watch()
            withTimeout(3_000) { vm.state.first { it != null && !it.available } }
            delay(500)
            assertEquals(5, calls)
            vm.stop()
        } finally { scope.cancel() }
    }

    @Test fun explicitReconnectCancelsOldProbeBeforePublishingConfirmedAccess() = runBlocking {
        val scope = CoroutineScope(coroutineContext + SupervisorJob())
        val entered = CompletableDeferred<Unit>()
        val cancelled = CompletableDeferred<Unit>()
        val connected = CompletableDeferred<Unit>()
        var first = true
        try {
            val vm = ModuleAccessViewModel(object : ModuleEnvironment {
                override val totalMemoryBytes = 0L
                override suspend fun availability(): ModuleAvailability {
                    if (!first) return ModuleAvailability(ModuleConnectionState.READY)
                    first = false
                    entered.complete(Unit)
                    try { awaitCancellation() } finally { cancelled.complete(Unit) }
                }
                override suspend fun reconnect(address: String) {
                    assertEquals("https://127.0.0.1:9092", address)
                    assertTrue(cancelled.isCompleted)
                    connected.complete(Unit)
                }
            }, scope)
            vm.watch()
            withTimeout(5_000) { entered.await(); vm.reconnect("https://127.0.0.1:9092"); connected.await() }
            assertTrue(vm.state.value!!.available)
            vm.stop()
        } finally { scope.cancel() }
    }

    @Test fun cancelledProbeIsNotACompletedDenial() = runBlocking {
        val scope = CoroutineScope(coroutineContext + SupervisorJob())
        val entered = CompletableDeferred<Unit>()
        val vm = model(scope) {
            entered.complete(Unit)
            throw CancellationException()
        }
        try {
            vm.watch()
            withTimeout(2_000) { entered.await() }
            delay(400)
            assertNull(vm.state.value)
        } finally { scope.cancel() }
    }
}
