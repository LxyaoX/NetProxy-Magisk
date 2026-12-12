package com.fanjv.netproxy.feature.apps.data

import android.content.ComponentCallbacks2
import android.graphics.BitmapFactory
import androidx.collection.LruCache
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import java.util.concurrent.atomic.AtomicBoolean
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit
import kotlinx.coroutines.withContext

object AppIconCache {
    private const val MAX_CACHE_KB = 8 * 1024
    private val cacheLock = Any()
    var revision by mutableLongStateOf(0L)
        private set
    var generation by mutableLongStateOf(0L)
        private set
    private val inFlight = mutableMapOf<String, Long>()
    private val lruCache = object : LruCache<String, ImageBitmap>(MAX_CACHE_KB) {
        override fun sizeOf(key: String, value: ImageBitmap): Int =
            ((value.width.toLong() * value.height * 4 + 1023) / 1024).coerceAtLeast(1).toInt()
    }

    fun cachedIcon(key: String): ImageBitmap? = synchronized(cacheLock) { lruCache[key] }

    internal suspend fun loadMissing(keys: Collection<String>, repository: AppPackageRepository) = coroutineScope {
        val (expectedGeneration, missing) = synchronized(cacheLock) {
            val gen = generation
            val pending = keys.distinct().filter { key ->
                if (key.isNotEmpty() && lruCache[key] == null && key !in inFlight) {
                    inFlight[key] = gen
                    true
                } else {
                    false
                }
            }
            gen to pending
        }
        if (missing.isEmpty()) return@coroutineScope
        val updated = AtomicBoolean(false)
        try {
            val slots = Semaphore(4)
            missing.map { key ->
                async {
                    try {
                        slots.withPermit {
                            try {
                                if (decodeAndCache(key, repository.icon(key), expectedGeneration)) {
                                    updated.set(true)
                                }
                            }
                            catch (error: CancellationException) { throw error }
                            catch (_: Exception) { }
                        }
                    } finally {
                        synchronized(cacheLock) {
                            if (inFlight[key] == expectedGeneration) inFlight.remove(key)
                        }
                    }
                }
            }.awaitAll()
        } finally {
            synchronized(cacheLock) {
                for (key in missing) {
                    if (inFlight[key] == expectedGeneration) inFlight.remove(key)
                }
                if (updated.get() && generation == expectedGeneration) {
                    revision++
                }
            }
        }
    }

    suspend fun putIcon(key: String, bytes: ByteArray, expectedGeneration: Long) {
        if (decodeAndCache(key, bytes, expectedGeneration)) {
            synchronized(cacheLock) {
                if (generation == expectedGeneration) revision++
            }
        }
    }

    private suspend fun decodeAndCache(key: String, bytes: ByteArray, expectedGeneration: Long): Boolean =
        withContext(Dispatchers.Default) {
            val image = BitmapFactory.decodeByteArray(bytes, 0, bytes.size)?.asImageBitmap() ?: return@withContext false
            currentCoroutineContext().ensureActive()
            synchronized(cacheLock) {
                if (generation != expectedGeneration) return@synchronized false
                lruCache.put(key, image)
                true
            }
        }

    fun trimMemory(level: Int) {
        if (level >= ComponentCallbacks2.TRIM_MEMORY_UI_HIDDEN) clear()
    }

    fun clear() = synchronized(cacheLock) {
        generation++
        revision++
        inFlight.clear()
        lruCache.evictAll()
    }
}
