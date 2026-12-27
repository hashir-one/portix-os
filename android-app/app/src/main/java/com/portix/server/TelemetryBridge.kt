package com.portix.server

import android.app.ActivityManager
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.net.TrafficStats
import android.os.BatteryManager
import android.os.Build
import android.os.Environment
import android.os.StatFs
import android.os.SystemClock
import org.json.JSONObject
import java.io.BufferedReader
import java.io.File
import java.io.InputStreamReader
import java.util.Locale
import java.net.Inet4Address
import java.net.InetAddress
import java.net.NetworkInterface
import java.net.ServerSocket
import java.net.Socket
import java.security.SecureRandom
import java.util.concurrent.Executors

/**
 * Loopback-only authenticated HTTP bridge (127.0.0.1:<ephemeral>) exposing native
 * Android telemetry (battery, temperature, keep-alive flags, RAM, storage, Wi-Fi IP)
 * to the supervised Go Portix binary without needing ADB or root.
 */
class TelemetryBridge(
    private val context: Context,
    private val stateProvider: () -> ServiceRuntimeState
) {
    data class ServiceRuntimeState(
        val wakeLockHeld: Boolean,
        val wifiLockHeld: Boolean,
        val foregroundActive: Boolean
    )

    data class BatterySnapshot(
        val level: Int,
        val charging: Boolean,
        val pluggedType: String,
        val tempC: Double,
        val health: String
    )

    val token: String = ByteArray(24).also { SecureRandom().nextBytes(it) }
        .joinToString("") { "%02x".format(it) }

    @Volatile
    var port: Int = 0
        private set

    @Volatile
    private var running = false
    private var serverSocket: ServerSocket? = null
    private val executor = Executors.newCachedThreadPool()

    fun start(): String {
        val ss = ServerSocket(0, 16, InetAddress.getByName("127.0.0.1"))
        serverSocket = ss
        port = ss.localPort
        running = true

        executor.execute {
            while (running) {
                try {
                    val client = ss.accept()
                    executor.execute { handle(client) }
                } catch (_: Exception) {
                    if (!running) break
                }
            }
        }
        return "http://127.0.0.1:$port"
    }

    fun stop() {
        running = false
        try {
            serverSocket?.close()
        } catch (_: Exception) {
        }
        executor.shutdownNow()
    }

    private fun handle(socket: Socket) {
        socket.use { s ->
            s.soTimeout = 3000
            val reader = BufferedReader(InputStreamReader(s.getInputStream()))
            val requestLine = reader.readLine() ?: return
            var headerToken = ""
            while (true) {
                val line = reader.readLine() ?: break
                if (line.isEmpty()) break
                if (line.startsWith("X-Portix-Token:", ignoreCase = true)) {
                    headerToken = line.substringAfter(":").trim()
                }
            }

            if (headerToken != token) {
                writeResponse(s, "403 Forbidden", """{"error":"forbidden"}""")
                return
            }

            if (requestLine.startsWith("GET /telemetry")) {
                writeResponse(s, "200 OK", buildTelemetryJson(context, stateProvider()).toString())
            } else {
                writeResponse(s, "404 Not Found", """{"error":"not found"}""")
            }
        }
    }

    private fun writeResponse(socket: Socket, status: String, body: String) {
        val bytes = body.toByteArray(Charsets.UTF_8)
        val header = buildString {
            append("HTTP/1.1 ").append(status).append("\r\n")
            append("Content-Type: application/json\r\n")
            append("Content-Length: ").append(bytes.size).append("\r\n")
            append("Connection: close\r\n\r\n")
        }.toByteArray(Charsets.UTF_8)
        socket.getOutputStream().apply {
            write(header)
            write(bytes)
            flush()
        }
    }

    companion object {
        fun readBattery(context: Context): BatterySnapshot {
            val intent = context.registerReceiver(null, IntentFilter(Intent.ACTION_BATTERY_CHANGED))
            val level = intent?.getIntExtra(BatteryManager.EXTRA_LEVEL, -1) ?: -1
            val scale = intent?.getIntExtra(BatteryManager.EXTRA_SCALE, 100) ?: 100
            val pct = if (level >= 0 && scale > 0) (level * 100) / scale else 0
            val status = intent?.getIntExtra(BatteryManager.EXTRA_STATUS, -1) ?: -1
            val charging = status == BatteryManager.BATTERY_STATUS_CHARGING ||
                status == BatteryManager.BATTERY_STATUS_FULL
            val plugged = when (intent?.getIntExtra(BatteryManager.EXTRA_PLUGGED, 0) ?: 0) {
                BatteryManager.BATTERY_PLUGGED_AC -> "AC"
                BatteryManager.BATTERY_PLUGGED_USB -> "USB"
                BatteryManager.BATTERY_PLUGGED_WIRELESS -> "Wireless"
                else -> "None"
            }
            val tempTenths = intent?.getIntExtra(BatteryManager.EXTRA_TEMPERATURE, 0) ?: 0
            val health = when (intent?.getIntExtra(BatteryManager.EXTRA_HEALTH, -1) ?: -1) {
                BatteryManager.BATTERY_HEALTH_GOOD -> "Good"
                BatteryManager.BATTERY_HEALTH_OVERHEAT -> "Overheat"
                BatteryManager.BATTERY_HEALTH_COLD -> "Cold"
                BatteryManager.BATTERY_HEALTH_DEAD -> "Dead"
                BatteryManager.BATTERY_HEALTH_OVER_VOLTAGE -> "Over-Voltage"
                else -> "Unknown"
            }
            return BatterySnapshot(pct, charging, plugged, tempTenths / 10.0, health)
        }

        fun getLocalIpv4(): String {
            return try {
                val ifaces = NetworkInterface.getNetworkInterfaces()
                while (ifaces != null && ifaces.hasMoreElements()) {
                    val nif = ifaces.nextElement()
                    if (!nif.isUp || nif.isLoopback) continue
                    val addrs = nif.inetAddresses
                    while (addrs.hasMoreElements()) {
                        val addr = addrs.nextElement()
                        if (addr is Inet4Address && !addr.isLoopbackAddress) {
                            return addr.hostAddress ?: ""
                        }
                    }
                }
                ""
            } catch (_: Exception) {
                ""
            }
        }

        private fun readProp(name: String): String {
            return try {
                val cls = Class.forName("android.os.SystemProperties")
                val method = cls.getMethod("get", String::class.java, String::class.java)
                (method.invoke(null, name, "") as? String)?.trim() ?: ""
            } catch (_: Exception) {
                ""
            }
        }

        private fun buildOsLabel(): String {
            val base = "Android ${Build.VERSION.RELEASE} (API ${Build.VERSION.SDK_INT})"
            val harmony = readProp("hw_sc.build.platform.version")
            if (harmony.isNotEmpty()) return "HarmonyOS $harmony ($base)"
            val miui = readProp("ro.miui.ui.version.name")
            if (miui.isNotEmpty()) return "MIUI $miui ($base)"
            val oneui = readProp("ro.build.version.oneui")
            if (oneui.isNotEmpty()) return "One UI ($base)"
            val coloros = readProp("ro.build.version.opporom")
            if (coloros.isNotEmpty()) return "ColorOS $coloros ($base)"
            return base
        }

        private fun readCpuClusters(): Pair<String, Double> {
            val maxFreqs = mutableMapOf<Int, Int>() // freqMHz -> core count
            var pctSum = 0.0
            var pctCount = 0
            val cpuRoot = File("/sys/devices/system/cpu")
            val dirs = cpuRoot.listFiles { f -> f.isDirectory && Regex("^cpu[0-9]+$").matches(f.name) }
                ?: emptyArray()
            for (d in dirs) {
                val maxKhz = File(d, "cpufreq/cpuinfo_max_freq").takeIf { it.canRead() }
                    ?.runCatching { readText().trim().toLong() }?.getOrNull() ?: continue
                if (maxKhz <= 0L) continue
                val ghzKey = ((maxKhz + 5_000L) / 10_000L).toInt() // 10 MHz bucket
                maxFreqs[ghzKey] = (maxFreqs[ghzKey] ?: 0) + 1
                val curKhz = File(d, "cpufreq/scaling_cur_freq").takeIf { it.canRead() }
                    ?.runCatching { readText().trim().toLong() }?.getOrNull()
                if (curKhz != null && curKhz > 0L) {
                    pctSum += (curKhz.toDouble() / maxKhz.toDouble()).coerceIn(0.0, 1.0) * 100.0
                    pctCount++
                }
            }
            val total = if (dirs.isNotEmpty()) dirs.size else Runtime.getRuntime().availableProcessors()
            val summary = if (maxFreqs.isNotEmpty()) {
                val parts = maxFreqs.entries.sortedBy { it.key }.map { (bucket, cnt) ->
                    "${cnt}×${String.format(Locale.US, "%.2f", bucket / 100.0)} GHz"
                }
                "${parts.joinToString(" + ")} ($total cores)"
            } else {
                "$total cores"
            }
            val avgPct = if (pctCount > 0) pctSum / pctCount else 0.0
            return summary to avgPct
        }

        fun buildTelemetryJson(context: Context, state: ServiceRuntimeState): JSONObject {
            val bat = readBattery(context)
            val am = context.getSystemService(Context.ACTIVITY_SERVICE) as ActivityManager
            val memInfo = ActivityManager.MemoryInfo().also { am.getMemoryInfo(it) }
            val stat = StatFs(Environment.getDataDirectory().path)
            val rxBytes = TrafficStats.getTotalRxBytes().let { if (it < 0) 0L else it }
            val txBytes = TrafficStats.getTotalTxBytes().let { if (it < 0) 0L else it }
            val (cpuSummary, cpuCurPct) = readCpuClusters()
            val hw = Build.HARDWARE.ifBlank { readProp("ro.board.platform") }

            return JSONObject().apply {
                put("model", Build.MODEL)
                put("manufacturer", Build.MANUFACTURER)
                put("android_version", Build.VERSION.RELEASE)
                put("os_label", buildOsLabel())
                put("hardware", hw)
                put("cpu_summary", cpuSummary)
                put("cpu_cur_pct", cpuCurPct)
                put("sdk_int", Build.VERSION.SDK_INT)
                put("battery_level", bat.level)
                put("charging", bat.charging)
                put("plugged_type", bat.pluggedType)
                put("battery_temp_c", bat.tempC)
                put("battery_health", bat.health)
                put("wifi_ip", getLocalIpv4())
                put("rx_bytes", rxBytes)
                put("tx_bytes", txBytes)
                put("ignoring_battery_optimizations", KeepAliveHelper.isIgnoringBatteryOptimizations(context))
                put("notifications_enabled", KeepAliveHelper.areNotificationsEnabled(context))
                put("wake_lock_held", state.wakeLockHeld)
                put("wifi_lock_held", state.wifiLockHeld)
                put("foreground_service_active", state.foregroundActive)
                put("total_ram_bytes", memInfo.totalMem)
                put("avail_ram_bytes", memInfo.availMem)
                put("total_storage_bytes", stat.totalBytes)
                put("avail_storage_bytes", stat.availableBytes)
                put("uptime_sec", SystemClock.elapsedRealtime() / 1000L)
            }
        }
    }
}
