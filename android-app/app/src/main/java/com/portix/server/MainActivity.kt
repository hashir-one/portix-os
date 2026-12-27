package com.portix.server

import android.Manifest
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.text.InputType
import android.view.Gravity
import android.view.ViewGroup
import android.widget.Button
import android.widget.CheckBox
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AppCompatActivity
import androidx.core.content.ContextCompat

class MainActivity : AppCompatActivity() {

    private lateinit var statusPill: TextView
    private lateinit var toggleBtn: Button
    private lateinit var metricsView: TextView
    private lateinit var checksView: TextView
    private lateinit var logView: TextView
    private lateinit var batteryBtn: Button
    private lateinit var notifBtn: Button
    private lateinit var oemBtn: Button
    private lateinit var quickTunnelBtn: Button
    private lateinit var quickTunnelStatusView: TextView
    private lateinit var quickTunnelUrlView: TextView
    private lateinit var mailStatusView: TextView
    private lateinit var gmailUserInput: EditText
    private lateinit var gmailPassInput: EditText
    private lateinit var gmailToInput: EditText
    private lateinit var autoEmailBox: CheckBox
    private val handler = Handler(Looper.getMainLooper())

    private val notifLauncher = registerForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) { refreshUI() }

    private val tick = object : Runnable {
        override fun run() {
            refreshUI()
            handler.postDelayed(this, 2500L)
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        buildUI()

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
            ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS)
            != PackageManager.PERMISSION_GRANTED
        ) {
            notifLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
        }

        // Auto-start 24/7 server on launch unless explicitly stopped previously.
        val prefs = getSharedPreferences(KeepAliveHelper.PREFS_NAME, Context.MODE_PRIVATE)
        if (!prefs.contains(KeepAliveHelper.KEY_RUNNING_WANTED)) {
            prefs.edit().putBoolean(KeepAliveHelper.KEY_RUNNING_WANTED, true).apply()
        }
        if (prefs.getBoolean(KeepAliveHelper.KEY_RUNNING_WANTED, true) && !PortixForegroundService.isRunning) {
            PortixForegroundService.start(this)
        }
    }

    override fun onResume() {
        super.onResume()
        refreshUI()
        handler.post(tick)
    }

    override fun onPause() {
        handler.removeCallbacks(tick)
        super.onPause()
    }

    private fun buildUI() {
        val scroll = ScrollView(this).apply {
            setBackgroundColor(Color.parseColor("#0B1120"))
        }
        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(40, 56, 40, 56)
        }

        // Header
        val headerRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }
        val title = TextView(this).apply {
            text = "Portix Server"
            textSize = 24f
            setTypeface(typeface, Typeface.BOLD)
            setTextColor(Color.WHITE)
            layoutParams = LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f)
        }
        statusPill = TextView(this).apply {
            text = "STOPPED"
            textSize = 12f
            setTypeface(typeface, Typeface.BOLD)
            setPadding(24, 10, 24, 10)
            setTextColor(Color.WHITE)
        }
        headerRow.addView(title)
        headerRow.addView(statusPill)
        root.addView(headerRow)

        val sub = TextView(this).apply {
            text = "Android 24/7 Host • Cloudflare Dual-Tunnel • Remote Lab"
            textSize = 13f
            setTextColor(Color.parseColor("#94A3B8"))
            setPadding(0, 8, 0, 28)
        }
        root.addView(sub)

        // Primary controls
        val controls = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
        }
        toggleBtn = styledButton("Start Server", "#0284C7").apply {
            layoutParams = LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f).apply {
                marginEnd = 12
            }
            setOnClickListener {
                if (PortixForegroundService.isRunning) {
                    PortixForegroundService.stop(this@MainActivity)
                } else {
                    PortixForegroundService.start(this@MainActivity)
                }
                handler.postDelayed({ refreshUI() }, 400L)
            }
        }
        val openBtn = styledButton("Open Web Panel", "#0F766E").apply {
            layoutParams = LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f).apply {
                marginStart = 12
            }
            setOnClickListener {
                startActivity(Intent(this@MainActivity, PanelWebActivity::class.java))
            }
        }
        controls.addView(toggleBtn)
        controls.addView(openBtn)
        root.addView(controls)

        // Metrics card
        metricsView = TextView(this).apply {
            textSize = 13.5f
            setTextColor(Color.parseColor("#E2E8F0"))
            setLineSpacing(6f, 1.15f)
        }
        root.addView(card("Device & Network", metricsView))

        // Keep-alive checklist card
        val kaContainer = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        checksView = TextView(this).apply {
            textSize = 13.5f
            setTextColor(Color.parseColor("#E2E8F0"))
            setLineSpacing(6f, 1.15f)
            setPadding(0, 0, 0, 20)
        }
        batteryBtn = styledButton("1. Set Battery Unrestricted", "#1E293B").apply {
            setOnClickListener { KeepAliveHelper.requestIgnoreBatteryOptimizations(this@MainActivity) }
        }
        notifBtn = styledButton("2. Allow Persistent Notifications", "#1E293B").apply {
            setOnClickListener {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                    notifLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
                } else {
                    KeepAliveHelper.openNotificationSettings(this@MainActivity)
                }
            }
        }
        oemBtn = styledButton("3. Open HarmonyOS / OEM App Launch", "#1E293B").apply {
            setOnClickListener { KeepAliveHelper.openOemAutoStartSettings(this@MainActivity) }
        }
        val prefs = getSharedPreferences(KeepAliveHelper.PREFS_NAME, Context.MODE_PRIVATE)
        val thermalBox = CheckBox(this).apply {
            text = "Thermal Guard: auto-pause at 46°C"
            setTextColor(Color.parseColor("#E2E8F0"))
            isChecked = prefs.getBoolean(KeepAliveHelper.KEY_THERMAL_GUARD, true)
            setOnCheckedChangeListener { _, checked ->
                prefs.edit().putBoolean(KeepAliveHelper.KEY_THERMAL_GUARD, checked).apply()
            }
        }
        kaContainer.addView(checksView)
        kaContainer.addView(batteryBtn)
        kaContainer.addView(spacer(10))
        kaContainer.addView(notifBtn)
        kaContainer.addView(spacer(10))
        kaContainer.addView(oemBtn)
        kaContainer.addView(spacer(14))
        kaContainer.addView(thermalBox)
        root.addView(card("24/7 Keep-Alive Permissions", kaContainer))

        // Temporary Cloudflare Quick Tunnel + Gmail Alert card
        val qtContainer = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        quickTunnelStatusView = TextView(this).apply {
            textSize = 13f
            setTextColor(Color.parseColor("#E2E8F0"))
        }
        quickTunnelUrlView = TextView(this).apply {
            textSize = 12f
            typeface = Typeface.MONOSPACE
            setTextColor(Color.parseColor("#38BDF8"))
            setTextIsSelectable(true)
            setPadding(0, 8, 0, 14)
        }
        val qtButtons = LinearLayout(this).apply { orientation = LinearLayout.HORIZONTAL }
        quickTunnelBtn = styledButton("Start Temp Setup Link", "#0284C7").apply {
            layoutParams = LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f).apply {
                marginEnd = 10
            }
            setOnClickListener {
                if (PortixForegroundService.quickTunnelRunning) {
                    PortixForegroundService.stopQuickTunnel(this@MainActivity)
                } else {
                    PortixForegroundService.startQuickTunnel(this@MainActivity)
                }
                handler.postDelayed({ refreshUI() }, 500L)
            }
        }
        val copyBtn = styledButton("Copy Link", "#1E293B").apply {
            setOnClickListener {
                val url = PortixForegroundService.quickTunnelUrl
                if (url.isNotEmpty()) {
                    val cm = getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
                    cm.setPrimaryClip(ClipData.newPlainText("Portix Setup URL", url))
                    Toast.makeText(this@MainActivity, "Copied setup link", Toast.LENGTH_SHORT).show()
                }
            }
        }
        qtButtons.addView(quickTunnelBtn)
        qtButtons.addView(copyBtn)

        gmailUserInput = styledInput("Sender Gmail (e.g. you@gmail.com)", prefs.getString(KeepAliveHelper.KEY_GMAIL_USER, "") ?: "", InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_EMAIL_ADDRESS)
        gmailPassInput = styledInput("Google App Password (16 chars)", prefs.getString(KeepAliveHelper.KEY_GMAIL_APP_PASS, "") ?: "", InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD)
        gmailToInput = styledInput("Recipient Email (blank = sender)", prefs.getString(KeepAliveHelper.KEY_GMAIL_RECIPIENT, "") ?: "", InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_EMAIL_ADDRESS)
        autoEmailBox = CheckBox(this).apply {
            text = "Auto-email temp link when started"
            setTextColor(Color.parseColor("#E2E8F0"))
            isChecked = prefs.getBoolean(KeepAliveHelper.KEY_AUTO_EMAIL_TUNNEL, true)
            setOnCheckedChangeListener { _, checked ->
                prefs.edit().putBoolean(KeepAliveHelper.KEY_AUTO_EMAIL_TUNNEL, checked).apply()
            }
        }

        val mailBtns = LinearLayout(this).apply { orientation = LinearLayout.HORIZONTAL }
        val saveMailBtn = styledButton("Save Mail", "#0F766E").apply {
            layoutParams = LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f).apply { marginEnd = 10 }
            setOnClickListener {
                prefs.edit()
                    .putString(KeepAliveHelper.KEY_GMAIL_USER, gmailUserInput.text.toString().trim())
                    .putString(KeepAliveHelper.KEY_GMAIL_APP_PASS, gmailPassInput.text.toString().replace("\\s+".toRegex(), ""))
                    .putString(KeepAliveHelper.KEY_GMAIL_RECIPIENT, gmailToInput.text.toString().trim())
                    .apply()
                mailStatusView.text = "Saved locally (private storage only)."
            }
        }
        val testMailBtn = styledButton("Test Mail", "#1E293B").apply {
            layoutParams = LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f).apply { marginStart = 10 }
            setOnClickListener {
                val u = gmailUserInput.text.toString().trim()
                val p = gmailPassInput.text.toString().replace("\\s+".toRegex(), "")
                val to = gmailToInput.text.toString().trim().ifEmpty { u }
                mailStatusView.text = "Sending test email..."
                Thread {
                    val res = GmailSmtpClient.send(
                        senderEmail = u,
                        appPassword = p,
                        recipientEmail = to,
                        subject = "Portix Server — Gmail Test",
                        body = "Portix Server email alerts are working on ${Build.MANUFACTURER} ${Build.MODEL}."
                    )
                    runOnUiThread { mailStatusView.text = res.message }
                }.start()
            }
        }
        mailBtns.addView(saveMailBtn)
        mailBtns.addView(testMailBtn)
        mailStatusView = TextView(this).apply {
            textSize = 12f
            setTextColor(Color.parseColor("#94A3B8"))
            setPadding(0, 10, 0, 0)
        }

        qtContainer.addView(quickTunnelStatusView)
        qtContainer.addView(quickTunnelUrlView)
        qtContainer.addView(qtButtons)
        qtContainer.addView(spacer(18))
        qtContainer.addView(gmailUserInput)
        qtContainer.addView(spacer(10))
        qtContainer.addView(gmailPassInput)
        qtContainer.addView(spacer(10))
        qtContainer.addView(gmailToInput)
        qtContainer.addView(spacer(8))
        qtContainer.addView(autoEmailBox)
        qtContainer.addView(spacer(10))
        qtContainer.addView(mailBtns)
        qtContainer.addView(mailStatusView)
        root.addView(card("Temp Setup Link & Gmail Alert", qtContainer))

        // Logs card
        logView = TextView(this).apply {
            textSize = 11.5f
            typeface = Typeface.MONOSPACE
            setTextColor(Color.parseColor("#93C5FD"))
        }
        root.addView(card("Server Log (tail)", logView))

        scroll.addView(root)
        setContentView(scroll)
    }

    private fun refreshUI() {
        val running = PortixForegroundService.isRunning
        statusPill.text = if (running) "RUNNING" else "STOPPED"
        statusPill.background = rounded(if (running) "#059669" else "#475569", 99f)
        toggleBtn.text = if (running) "Stop Server" else "Start Server"
        toggleBtn.background = rounded(if (running) "#B91C1C" else "#0284C7", 18f)

        val bat = TelemetryBridge.readBattery(this)
        val ip = TelemetryBridge.getLocalIpv4().ifEmpty { "offline" }
        val tempWarn = if (bat.tempC >= 42.0) " (WARM!)" else ""
        val qemuOk = java.io.File(applicationInfo.nativeLibraryDir, "libqemu-system-aarch64.so").exists()
        val vmDir = java.io.File(filesDir, "portix/docker-vm")
        val bundleOk = listOf("vmlinuz-virt", "initramfs-docker.cpio.gz", "alpine-rootfs.sqfs")
            .all { java.io.File(vmDir, it).exists() }
        val dockerStatus = when {
            !qemuOk -> "QEMU not bundled"
            !bundleOk -> "Bundle missing (download in panel)"
            else -> "Ready (control in /docker)"
        }
        metricsView.text = buildString {
            append("Model: ${Build.MANUFACTURER} ${Build.MODEL} (Android ${Build.VERSION.RELEASE})\n")
            append("Battery: ${bat.level}% • ${if (bat.charging) "Charging (${bat.pluggedType})" else "Discharging"}\n")
            append("Temp: ${bat.tempC}°C$tempWarn • Health: ${bat.health}\n")
            append("Panel URL: http://127.0.0.1:8443\n")
            append("LAN IP: $ip\n")
            append("Docker VM: $dockerStatus")
            if (PortixForegroundService.lastError.isNotEmpty()) {
                append("\nLast note: ${PortixForegroundService.lastError}")
            }
        }

        val dozeOk = KeepAliveHelper.isIgnoringBatteryOptimizations(this)
        val notifOk = KeepAliveHelper.areNotificationsEnabled(this)
        val wlOk = PortixForegroundService.wakeLockActive
        val wifiOk = PortixForegroundService.wifiLockActive
        checksView.text = buildString {
            append("${mark(dozeOk)} Battery Unrestricted (Doze bypass)\n")
            append("${mark(notifOk)} Persistent Foreground Notification\n")
            append("${mark(wlOk)} Partial WakeLock held\n")
            append("${mark(wifiOk)} Wi-Fi High-Perf Lock held\n")
            append("${mark(true)} Boot Auto-Start + 15m Watchdog armed")
            if (KeepAliveHelper.isHuaweiOrHonor()) {
                append("\n• Honor/Huawei detected: tap button 3 and set App launch → Manage manually (all 3 ON).")
            }
        }

        batteryBtn.isEnabled = !dozeOk
        batteryBtn.alpha = if (dozeOk) 0.55f else 1f
        notifBtn.isEnabled = !notifOk
        notifBtn.alpha = if (notifOk) 0.55f else 1f

        val qtRunning = PortixForegroundService.quickTunnelRunning
        quickTunnelBtn.text = if (qtRunning) "Stop Temp Link" else "Start Temp Setup Link"
        quickTunnelBtn.background = rounded(if (qtRunning) "#B91C1C" else "#0284C7", 18f)
        quickTunnelStatusView.text = "Status: ${PortixForegroundService.quickTunnelStatus}"
        quickTunnelUrlView.text = PortixForegroundService.quickTunnelUrl.ifEmpty { "(no active temp link)" }
        if (PortixForegroundService.lastMailStatus.isNotEmpty() && mailStatusView.text.isEmpty()) {
            mailStatusView.text = PortixForegroundService.lastMailStatus
        }

        val logFile = PortixForegroundService.serverLogFile(this)
        if (logFile.exists()) {
            val lines = runCatching { logFile.readLines().takeLast(20) }.getOrDefault(emptyList())
            logView.text = if (lines.isEmpty()) "(empty log)" else lines.joinToString("\n")
        } else {
            logView.text = "(waiting for server startup...)"
        }
    }

    private fun mark(ok: Boolean) = if (ok) "✓" else "!"

    private fun card(title: String, child: android.view.View): LinearLayout {
        return LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            background = rounded("#111827", 24f)
            setPadding(32, 28, 32, 28)
            layoutParams = LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT
            ).apply { topMargin = 28 }
            addView(TextView(context).apply {
                text = title
                textSize = 15f
                setTypeface(typeface, Typeface.BOLD)
                setTextColor(Color.parseColor("#38BDF8"))
                setPadding(0, 0, 0, 14)
            })
            addView(child)
        }
    }

    private fun styledButton(label: String, colorHex: String): Button {
        return Button(this).apply {
            text = label
            isAllCaps = false
            setTextColor(Color.WHITE)
            background = rounded(colorHex, 18f)
            setPadding(24, 18, 24, 18)
        }
    }

    private fun styledInput(hintText: String, value: String, inputTypeFlags: Int): EditText {
        return EditText(this).apply {
            hint = hintText
            setText(value)
            inputType = inputTypeFlags
            setTextColor(Color.WHITE)
            setHintTextColor(Color.parseColor("#64748B"))
            background = rounded("#1E293B", 14f)
            setPadding(24, 20, 24, 20)
            textSize = 13.5f
        }
    }

    private fun spacer(dpHeight: Int) = android.view.View(this).apply {
        layoutParams = LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, dpHeight)
    }

    private fun rounded(hex: String, radius: Float) = GradientDrawable().apply {
        shape = GradientDrawable.RECTANGLE
        cornerRadius = radius
        setColor(Color.parseColor(hex))
    }
}
