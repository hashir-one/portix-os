package com.portix.server

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.Worker
import androidx.work.WorkerParameters
import java.util.concurrent.TimeUnit

class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val action = intent.action ?: return
        if (action == Intent.ACTION_BOOT_COMPLETED ||
            action == "android.intent.action.QUICKBOOT_POWERON" ||
            action == Intent.ACTION_MY_PACKAGE_REPLACED
        ) {
            val wanted = context.getSharedPreferences(KeepAliveHelper.PREFS_NAME, Context.MODE_PRIVATE)
                .getBoolean(KeepAliveHelper.KEY_RUNNING_WANTED, true)
            if (wanted) {
                PortixForegroundService.start(context)
            }
        }
    }
}

class RestartReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val wanted = context.getSharedPreferences(KeepAliveHelper.PREFS_NAME, Context.MODE_PRIVATE)
            .getBoolean(KeepAliveHelper.KEY_RUNNING_WANTED, false)
        if (wanted && !PortixForegroundService.isRunning) {
            PortixForegroundService.start(context)
        }
    }
}

class WatchdogWorker(context: Context, params: WorkerParameters) : Worker(context, params) {
    override fun doWork(): Result {
        val wanted = applicationContext.getSharedPreferences(KeepAliveHelper.PREFS_NAME, Context.MODE_PRIVATE)
            .getBoolean(KeepAliveHelper.KEY_RUNNING_WANTED, false)
        if (wanted && !PortixForegroundService.isRunning) {
            try {
                PortixForegroundService.start(applicationContext)
            } catch (_: Exception) {
                return Result.retry()
            }
        }
        return Result.success()
    }

    companion object {
        private const val WORK_NAME = "portix_keepalive_watchdog"

        fun schedule(context: Context) {
            val req = PeriodicWorkRequestBuilder<WatchdogWorker>(15, TimeUnit.MINUTES).build()
            WorkManager.getInstance(context).enqueueUniquePeriodicWork(
                WORK_NAME,
                ExistingPeriodicWorkPolicy.KEEP,
                req
            )
        }
    }
}
