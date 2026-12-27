package com.portix.server

import android.app.AlarmManager
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.wifi.WifiManager
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.PowerManager
import android.os.SystemClock
import androidx.core.app.NotificationCompat
import androidx.core.app.ServiceCompat
import org.json.JSONObject
import java.io.BufferedReader
import java.io.File
import java.io.InputStreamReader
import java.security.SecureRandom
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.math.min

class PortixForegroundService : Service() {

    companion object {
        const val CHANNEL_ID = "portix_server_channel"
        const val NOTIFICATION_ID = 1001
        const val ACTION_START = "com.portix.server.ACTION_START"
        const val ACTION_STOP = "com.portix.server.ACTION_STOP"
        const val ACTION_START_QUICK_TUNNEL = "com.portix.server.ACTION_START_QUICK_TUNNEL"
        const val ACTION_STOP_QUICK_TUNNEL = "com.portix.server.ACTION_STOP_QUICK_TUNNEL"
        const val THERMAL_DOCKER_PAUSE_C = 45.0
        const val THERMAL_DOCKER_RESUME_C = 41.0
        const val THERMAL_CRITICAL_C = 46.0
        const val QUICK_TUNNEL_TIMEOUT_MS = 30 * 60 * 1000L

        private val TRY_CF_REGEX = Regex("""https://[a-z0-9-]+\.trycloudflare\.com""")

        @Volatile
        var isRunning: Boolean = false
            private set

        @Volatile
        var wakeLockActive: Boolean = false
            private set

        @Volatile
        var wifiLockActive: Boolean = false
            private set

        @Volatile
        var lastError: String = ""
            private set

        @Volatile
        var quickTunnelRunning: Boolean = false
            private set

        @Volatile
        var quickTunnelUrl: String = ""
            private set

        @Volatile
        var quickTunnelStatus: String = "Stopped"
            private set

        @Volatile
        var lastMailStatus: String = ""
            private set

        fun start(context: Context) {
            val intent = Intent(context, PortixForegroundService::class.java).apply {
                action = ACTION_START
            }
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                context.startForegroundService(intent)
            } else {
                context.startService(intent)
            }
        }

        fun startQuickTunnel(context: Context) {
            val intent = Intent(context, PortixForegroundService::class.java).apply {
                action = ACTION_START_QUICK_TUNNEL
            }
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                context.startForegroundService(intent)
            } else {
                context.startService(intent)
            }
        }

        fun stopQuickTunnel(context: Context) {
            val intent = Intent(context, PortixForegroundService::class.java).apply {
                action = ACTION_STOP_QUICK_TUNNEL
            }
            context.startService(intent)
        }

        fun getOrCreateSetupToken(context: Context): String {
            val prefs = context.getSharedPreferences(KeepAliveHelper.PREFS_NAME, Context.MODE_PRIVATE)
            var tok = prefs.getString(KeepAliveHelper.KEY_SETUP_TOKEN, "") ?: ""
            if (tok.length < 16) {
                tok = ByteArray(12).also { SecureRandom().nextBytes(it) }
                    .joinToString("") { "%02x".format(it) }
                prefs.edit().putString(KeepAliveHelper.KEY_SETUP_TOKEN, tok).apply()
            }
            return tok
        }

        fun isSetupComplete(context: Context): Boolean {
            return try {
                val f = File(context.filesDir, "portix/config.json")
                if (!f.exists()) return false
                val obj = JSONObject(f.readText())
                obj.optString("jwt_secret", "").isNotBlank()
            } catch (_: Exception) {
                false
            }
        }

        fun stop(context: Context) {
            context.getSharedPreferences(KeepAliveHelper.PREFS_NAME, Context.MODE_PRIVATE)
                .edit().putBoolean(KeepAliveHelper.KEY_RUNNING_WANTED, false).apply()
            val intent = Intent(context, PortixForegroundService::class.java).apply {
                action = ACTION_STOP
            }
            context.startService(intent)
        }

        fun serverLogFile(context: Context): File {
            return File(context.filesDir, "portix/logs/portix-server.log")
        }
    }

    private var wakeLock: PowerManager.WakeLock? = null
    private var wifiLock: WifiManager.WifiLock? = null
    private var bridge: TelemetryBridge? = null
    private var goProcess: Process? = null
    private var quickTunnelProcess: Process? = null
    private var quickTunnelThread: Thread? = null
    private var supervisorThread: Thread? = null
    private val shouldRun = AtomicBoolean(false)
    private val quickTunnelWanted = AtomicBoolean(false)
    private val handler = Handler(Looper.getMainLooper())
    private val quickTunnelTimeoutTask = Runnable {
        if (quickTunnelWanted.get()) {
            quickTunnelStatus = "Auto-stopped after 30 min timeout"
            stopQuickTunnelInternal()
        }
    }

    private val healthTick = object : Runnable {
        override fun run() {
            if (!shouldRun.get()) return
            val bat = TelemetryBridge.readBattery(this@PortixForegroundService)
            val thermalGuard = getSharedPreferences(KeepAliveHelper.PREFS_NAME, Context.MODE_PRIVATE)
                .getBoolean(KeepAliveHelper.KEY_THERMAL_GUARD, true)

            if (thermalGuard && bat.tempC >= THERMAL_CRITICAL_C) {
                lastError = "Paused automatically: battery reached ${bat.tempC}°C"
                updateNotification("Thermal Guard paused (${bat.tempC}°C) • tap to review")
                stopServerGracefully()
                return
            }

            // Load-shed Docker VM at 45°C before pausing the main server at 46°C
            val thermalSentinel = File(filesDir, "portix/docker-vm/thermal_pause")
            if (thermalGuard && bat.tempC >= THERMAL_DOCKER_PAUSE_C) {
                thermalSentinel.parentFile?.mkdirs()
                if (!thermalSentinel.exists()) {
                    thermalSentinel.writeText("${bat.tempC}")
                }
            } else if ((!thermalGuard || bat.tempC <= THERMAL_DOCKER_RESUME_C) && thermalSentinel.exists()) {
                thermalSentinel.delete()
            }

            if (quickTunnelWanted.get() && isSetupComplete(this@PortixForegroundService)) {
                quickTunnelStatus = "Setup complete — temp tunnel auto-stopped"
                stopQuickTunnelInternal()
            }

            val prefix = if (bat.tempC >= 42.0) "⚠ Warm" else "Running"
            val ip = TelemetryBridge.getLocalIpv4().ifEmpty { "localhost" }
            updateNotification("$prefix • ${bat.level}% • ${bat.tempC}°C • $ip:8443")
            handler.postDelayed(this, 30_000L)
        }
    }

    override fun onCreate() {
        super.onCreate()
        createNotificationChannel()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                stopServerGracefully()
                return START_NOT_STICKY
            }
            ACTION_STOP_QUICK_TUNNEL -> {
                quickTunnelStatus = "Stopped"
                stopQuickTunnelInternal()
                return START_STICKY
            }
        }

        getSharedPreferences(KeepAliveHelper.PREFS_NAME, Context.MODE_PRIVATE)
            .edit().putBoolean(KeepAliveHelper.KEY_RUNNING_WANTED, true).apply()

        enterForeground("Starting Portix server…")
        acquireLocks()
        WatchdogWorker.schedule(this)

        if (shouldRun.compareAndSet(false, true)) {
            isRunning = true
            lastError = ""
            startSupervisorLoop()
            handler.postDelayed(healthTick, 5_000L)
        }

        if (intent?.action == ACTION_START_QUICK_TUNNEL) {
            startQuickTunnelInternal()
        }
        return START_STICKY
    }

    override fun onTaskRemoved(rootIntent: Intent?) {
        val wanted = getSharedPreferences(KeepAliveHelper.PREFS_NAME, Context.MODE_PRIVATE)
            .getBoolean(KeepAliveHelper.KEY_RUNNING_WANTED, false)
        if (wanted) {
            val restartIntent = Intent(this, RestartReceiver::class.java)
            val pending = PendingIntent.getBroadcast(
                this,
                42,
                restartIntent,
                PendingIntent.FLAG_ONE_SHOT or PendingIntent.FLAG_IMMUTABLE
            )
            val am = getSystemService(Context.ALARM_SERVICE) as AlarmManager
            am.set(AlarmManager.ELAPSED_REALTIME_WAKEUP, SystemClock.elapsedRealtime() + 2000L, pending)
        }
        super.onTaskRemoved(rootIntent)
    }

    override fun onDestroy() {
        shouldRun.set(false)
        stopQuickTunnelInternal()
        handler.removeCallbacks(healthTick)
        goProcess?.let { proc ->
            proc.destroy()
            try {
                if (!proc.waitFor(4, java.util.concurrent.TimeUnit.SECONDS)) {
                    proc.destroyForcibly()
                }
            } catch (_: Exception) {
            }
        }
        bridge?.stop()
        releaseLocks()
        isRunning = false
        super.onDestroy()
    }

    override fun onBind(intent: Intent?): IBinder? = null

    private fun stopServerGracefully() {
        shouldRun.set(false)
        stopQuickTunnelInternal()
        handler.removeCallbacks(healthTick)
        goProcess?.let { proc ->
            proc.destroy()
            try {
                if (!proc.waitFor(4, java.util.concurrent.TimeUnit.SECONDS)) {
                    proc.destroyForcibly()
                }
            } catch (_: Exception) {
            }
        }
        bridge?.stop()
        releaseLocks()
        isRunning = false
        ServiceCompat.stopForeground(this, ServiceCompat.STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    private fun startQuickTunnelInternal() {
        if (quickTunnelWanted.get() && quickTunnelRunning) return
        val cfBin = File(applicationInfo.nativeLibraryDir, "libcloudflared.so")
        if (!cfBin.exists()) {
            quickTunnelStatus = "Error: libcloudflared.so missing"
            return
        }

        quickTunnelWanted.set(true)
        quickTunnelRunning = true
        quickTunnelUrl = ""
        quickTunnelStatus = "Starting temporary Cloudflare tunnel..."
        handler.removeCallbacks(quickTunnelTimeoutTask)
        handler.postDelayed(quickTunnelTimeoutTask, QUICK_TUNNEL_TIMEOUT_MS)

        val setupToken = getOrCreateSetupToken(this)
        val logFile = File(filesDir, "portix/logs/quick-tunnel.log").apply {
            parentFile?.mkdirs()
        }

        quickTunnelThread = Thread({
            var lastSentUrl = ""
            try {
                val pb = ProcessBuilder(
                    cfBin.absolutePath,
                    "tunnel",
                    "--url", "http://127.0.0.1:8443",
                    "--protocol", "http2",
                    "--no-autoupdate"
                )
                    .directory(File(filesDir, "portix").apply { mkdirs() })
                    .redirectErrorStream(true)
                pb.environment().apply {
                    put("SSL_CERT_DIR", "/system/etc/security/cacerts")
                    put("HOME", File(filesDir, "portix").absolutePath)
                    put("TMPDIR", cacheDir.absolutePath)
                }
                logFile.appendText("[quick-tunnel] Launching temporary trycloudflare tunnel\n")
                val proc = pb.start()
                quickTunnelProcess = proc

                BufferedReader(InputStreamReader(proc.inputStream)).use { reader ->
                    while (true) {
                        val line = reader.readLine() ?: break
                        logFile.appendText(line + "\n")
                        val match = TRY_CF_REGEX.find(line)
                        if (match != null && !match.value.equals("https://api.trycloudflare.com", ignoreCase = true)
                            && !match.value.equals("https://www.trycloudflare.com", ignoreCase = true)
                        ) {
                            val base = match.value
                            val fullUrl = if (isSetupComplete(this@PortixForegroundService)) {
                                base
                            } else {
                                "$base/setup?token=$setupToken"
                            }
                            if (fullUrl != lastSentUrl) {
                                quickTunnelUrl = fullUrl
                                quickTunnelStatus = "Live (auto-stops on setup complete or 30m)"
                                lastSentUrl = fullUrl
                                updateNotification("Temp link live • tap Open to view")
                                maybeEmailQuickTunnelUrl(fullUrl)
                            }
                        }
                    }
                }
                val code = proc.waitFor()
                logFile.appendText("[quick-tunnel] exited with code $code\n")
                if (quickTunnelWanted.get()) {
                    quickTunnelStatus = "Tunnel exited (code $code)"
                }
            } catch (e: Exception) {
                logFile.appendText("[quick-tunnel] error: ${e.message}\n")
                if (quickTunnelWanted.get()) {
                    quickTunnelStatus = "Error: ${e.message}"
                }
            } finally {
                quickTunnelRunning = false
                quickTunnelProcess = null
                quickTunnelWanted.set(false)
                handler.removeCallbacks(quickTunnelTimeoutTask)
            }
        }, "portix-quick-tunnel").apply { start() }
    }

    private fun stopQuickTunnelInternal() {
        quickTunnelWanted.set(false)
        handler.removeCallbacks(quickTunnelTimeoutTask)
        quickTunnelProcess?.destroy()
        quickTunnelProcess = null
        quickTunnelRunning = false
        quickTunnelUrl = ""
    }

    private fun maybeEmailQuickTunnelUrl(url: String) {
        val prefs = getSharedPreferences(KeepAliveHelper.PREFS_NAME, Context.MODE_PRIVATE)
        if (!prefs.getBoolean(KeepAliveHelper.KEY_AUTO_EMAIL_TUNNEL, true)) return
        val sender = prefs.getString(KeepAliveHelper.KEY_GMAIL_USER, "") ?: ""
        val pass = prefs.getString(KeepAliveHelper.KEY_GMAIL_APP_PASS, "") ?: ""
        val recipient = (prefs.getString(KeepAliveHelper.KEY_GMAIL_RECIPIENT, "") ?: "").ifBlank { sender }
        if (sender.isBlank() || pass.isBlank()) {
            lastMailStatus = "Skipped email: Gmail credentials not saved in app"
            return
        }
        val model = "${Build.MANUFACTURER} ${Build.MODEL}"
        val bat = TelemetryBridge.readBattery(this)
        val body = buildString {
            append("Your temporary Portix Server setup link is ready:\n\n")
            append("$url\n\n")
            append("Device: $model (Android ${Build.VERSION.RELEASE})\n")
            append("Battery: ${bat.level}% (${bat.tempC}°C)\n")
            append("LAN IP: ${TelemetryBridge.getLocalIpv4().ifEmpty { "unknown" }}\n\n")
            append("Security note:\n")
            append("- This link is protected by a one-time setup token and expires automatically once setup completes or after 30 minutes.\n")
            append("- After creating your Admin account, connect your permanent Cloudflare API token & domain (recommended: protect the panel tunnel with Cloudflare Access).\n")
        }
        val res = GmailSmtpClient.send(
            senderEmail = sender,
            appPassword = pass,
            recipientEmail = recipient,
            subject = "Portix Server — Temporary Setup Link ($model)",
            body = body
        )
        lastMailStatus = res.message
        File(filesDir, "portix/logs/quick-tunnel.log").appendText("[mailer] ${res.message}\n")
    }

    private fun startSupervisorLoop() {
        val dataDir = File(filesDir, "portix").apply { mkdirs() }
        val logDir = File(dataDir, "logs").apply { mkdirs() }
        val logFile = File(logDir, "portix-server.log")

        val nativeDir = File(applicationInfo.nativeLibraryDir)
        val portixBin = File(nativeDir, "libportix.so")
        val cfBin = File(nativeDir, "libcloudflared.so")

        bridge = TelemetryBridge(this) {
            TelemetryBridge.ServiceRuntimeState(
                wakeLockHeld = wakeLockActive,
                wifiLockHeld = wifiLockActive,
                foregroundActive = isRunning
            )
        }
        val bridgeUrl = bridge?.start() ?: ""
        val bridgeToken = bridge?.token ?: ""

        supervisorThread = Thread({
            var attempt = 0
            while (shouldRun.get()) {
                if (!portixBin.exists()) {
                    lastError = "Missing ${portixBin.absolutePath}"
                    logFile.appendText("[service] ERROR: $lastError\n")
                    updateNotification("Error: libportix.so missing")
                    break
                }
                val startMs = SystemClock.elapsedRealtime()
                try {
                    val pb = ProcessBuilder(portixBin.absolutePath)
                        .directory(dataDir)
                        .redirectErrorStream(true)
                        .redirectOutput(ProcessBuilder.Redirect.appendTo(logFile))
                    pb.environment().apply {
                        put("PORTIX_MODE", "android")
                        put("PORTIX_DATA_DIR", dataDir.absolutePath)
                        put("PORTIX_DB_PATH", File(dataDir, "panel.db").absolutePath)
                        put("PORTIX_LOG_DIR", logDir.absolutePath)
                        put("PORTIX_APPS_DIR", File(dataDir, "apps").absolutePath)
                        put("PORTIX_CLOUDFLARED_BIN", cfBin.absolutePath)
                        put("PORTIX_QEMU_BIN", File(nativeDir, "libqemu-system-aarch64.so").absolutePath)
                        put("PORTIX_DOCKER_VM_DIR", File(dataDir, "docker-vm").absolutePath)
                        put("PORTIX_TELEMETRY_URL", bridgeUrl)
                        put("PORTIX_TELEMETRY_TOKEN", bridgeToken)
                        put("PORTIX_SETUP_TOKEN", getOrCreateSetupToken(this@PortixForegroundService))
                        put("SSL_CERT_DIR", "/system/etc/security/cacerts")
                        put("HOME", dataDir.absolutePath)
                        put("TMPDIR", cacheDir.absolutePath)
                    }
                    logFile.appendText("[service] Launching libportix.so (cf=${cfBin.exists()})\n")
                    val proc = pb.start()
                    goProcess = proc
                    val code = proc.waitFor()
                    logFile.appendText("[service] libportix.so exited with code $code\n")
                    if (!shouldRun.get()) break
                    if (SystemClock.elapsedRealtime() - startMs > 60_000L) {
                        attempt = 0
                    }
                    lastError = "Exited with code $code — restarting"
                } catch (e: Exception) {
                    if (!shouldRun.get()) break
                    lastError = e.message ?: "spawn failed"
                    logFile.appendText("[service] Spawn error: $lastError\n")
                }

                attempt++
                val delaySec = min(1 shl min(attempt - 1, 5), 30)
                try {
                    Thread.sleep(delaySec * 1000L)
                } catch (_: InterruptedException) {
                    break
                }
            }
        }, "portix-supervisor").apply { start() }
    }

    private fun acquireLocks() {
        val pm = getSystemService(Context.POWER_SERVICE) as PowerManager
        if (wakeLock == null) {
            wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "portix:server-wakelock").apply {
                setReferenceCounted(false)
            }
        }
        if (wakeLock?.isHeld != true) {
            wakeLock?.acquire()
        }
        wakeLockActive = wakeLock?.isHeld == true

        val wm = applicationContext.getSystemService(Context.WIFI_SERVICE) as WifiManager
        if (wifiLock == null) {
            val mode = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                WifiManager.WIFI_MODE_FULL_LOW_LATENCY
            } else {
                @Suppress("DEPRECATION")
                WifiManager.WIFI_MODE_FULL_HIGH_PERF
            }
            wifiLock = wm.createWifiLock(mode, "portix:wifi-lock").apply {
                setReferenceCounted(false)
            }
        }
        if (wifiLock?.isHeld != true) {
            wifiLock?.acquire()
        }
        wifiLockActive = wifiLock?.isHeld == true
    }

    private fun releaseLocks() {
        try {
            if (wakeLock?.isHeld == true) wakeLock?.release()
        } catch (_: Exception) {
        }
        wakeLockActive = false
        try {
            if (wifiLock?.isHeld == true) wifiLock?.release()
        } catch (_: Exception) {
        }
        wifiLockActive = false
    }

    private fun enterForeground(text: String) {
        val notification = buildNotification(text)
        val type = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE
        } else {
            0
        }
        ServiceCompat.startForeground(this, NOTIFICATION_ID, notification, type)
    }

    private fun updateNotification(text: String) {
        val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        nm.notify(NOTIFICATION_ID, buildNotification(text))
    }

    private fun buildNotification(content: String): Notification {
        val openPending = PendingIntent.getActivity(
            this,
            1,
            Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )
        val stopPending = PendingIntent.getService(
            this,
            2,
            Intent(this, PortixForegroundService::class.java).apply { action = ACTION_STOP },
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )
        return NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_launcher_vector)
            .setContentTitle("Portix Server")
            .setContentText(content)
            .setContentIntent(openPending)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setPriority(NotificationCompat.PRIORITY_LOW)
            .addAction(0, "Open", openPending)
            .addAction(0, "Stop", stopPending)
            .build()
    }

    private fun createNotificationChannel() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val ch = NotificationChannel(
                CHANNEL_ID,
                "Portix 24/7 Server",
                NotificationManager.IMPORTANCE_LOW
            ).apply {
                description = "Keeps Portix server and Cloudflare Tunnels running continuously."
                setShowBadge(false)
            }
            (getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager)
                .createNotificationChannel(ch)
        }
    }
}
