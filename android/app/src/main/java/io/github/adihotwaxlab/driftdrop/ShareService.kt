package io.github.adihotwaxlab.driftdrop

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.Uri
import android.net.wifi.WifiManager
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.PowerManager
import android.util.Log
import org.json.JSONObject
import java.util.concurrent.Executors
import kotlin.concurrent.thread

/** Keeps this phone's files available to nearby devices while the app is closed. */
class ShareService : Service() {
    private lateinit var node: Node
    private lateinit var notifications: NotificationManager
    private lateinit var multicast: WifiManager.MulticastLock
    private lateinit var awake: PowerManager.WakeLock
    private val main = Handler(Looper.getMainLooper())
    private val work = Executors.newCachedThreadPool()
    @Volatile private var running = true

    private val networkChanges = object : ConnectivityManager.NetworkCallback() {
        override fun onLinkPropertiesChanged(network: Network, p: LinkProperties) = updateAddresses()
        override fun onLost(network: Network) = updateAddresses()
    }
    private val addressCheck = object : Runnable {
        override fun run() { // Android does not announce its own hotspot's address
            updateAddresses()
            main.postDelayed(this, 10_000)
        }
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        node = Node(this)
        notifications = getSystemService(NotificationManager::class.java)
        channel(CHANNEL_SHARING, R.string.channel_sharing, NotificationManager.IMPORTANCE_LOW)
        channel(CHANNEL_REQUESTS, R.string.channel_requests, NotificationManager.IMPORTANCE_HIGH)
        channel(CHANNEL_ACCESS, R.string.channel_access, NotificationManager.IMPORTANCE_DEFAULT)
        channel(CHANNEL_DOWNLOADS, R.string.channel_downloads, NotificationManager.IMPORTANCE_LOW)
        if (Build.VERSION.SDK_INT >= 29) startForeground(ID_SHARING, sharingNotification(), ServiceInfo.FOREGROUND_SERVICE_TYPE_CONNECTED_DEVICE)
        else startForeground(ID_SHARING, sharingNotification())

        multicast = applicationContext.getSystemService(WifiManager::class.java).createMulticastLock("driftdrop:discovery")
        multicast.acquire()
        awake = getSystemService(PowerManager::class.java).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "driftdrop:transfer")
        awake.setReferenceCounted(false)

        val any = NetworkRequest.Builder().removeCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN).build()
        getSystemService(ConnectivityManager::class.java).registerNetworkCallback(any, networkChanges)
        main.post(addressCheck)

        current = this
        thread(name = "node") { keepRunning() }
        thread(name = "events") { followEvents() }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                prefs(this).edit().putBoolean(PREF_SHARING, false).apply()
                stopSelf()
                return START_NOT_STICKY
            }
            ACTION_ANSWER -> answer(intent.getStringExtra("id")!!, intent.getStringExtra("state")!!)
            ACTION_DOWNLOAD -> download(intent.dataString!!)
        }
        return START_STICKY
    }

    override fun onDestroy() {
        running = false
        current = null
        main.removeCallbacks(addressCheck)
        getSystemService(ConnectivityManager::class.java).unregisterNetworkCallback(networkChanges)
        Hotspot.stop()
        node.stop()
        multicast.release()
        if (awake.isHeld) awake.release()
        work.shutdownNow()
        super.onDestroy()
    }

    private fun updateAddresses() {
        if (running) try {
            node.writeAddresses()
        } catch (e: Exception) {
            Log.w(TAG, "could not read network addresses", e)
        }
    }

    private fun keepRunning() {
        while (running) {
            val started = System.currentTimeMillis()
            try {
                node.run()
            } catch (e: Exception) {
                Log.e(TAG, "could not start sharing", e)
            }
            if (running && System.currentTimeMillis() - started < 10_000) Thread.sleep(3_000)
        }
    }

    // Requests and accesses, told to the owner as they happen

    private fun followEvents() {
        while (running) {
            try {
                val c = node.open("GET", "/api/events", readTimeout = 0)
                if (c.responseCode == 200) {
                    var event = ""
                    c.inputStream.bufferedReader().forEachLine { line ->
                        if (line.startsWith("event:")) event = line.substring(6).trim()
                        else if (line.startsWith("data:")) handle(event, JSONObject(line.substring(5)))
                    }
                }
                c.disconnect()
            } catch (e: Exception) {
                if (running) Log.i(TAG, "event stream: ${e.javaClass.simpleName}")
            }
            if (running) try { Thread.sleep(1_000) } catch (_: InterruptedException) { return }
        }
    }

    private fun handle(event: String, data: JSONObject) {
        val id = data.optString("id")
        val name = data.optString("name").ifBlank { getString(R.string.unnamed_device) }
        when (event) {
            "request" -> {
                val code = data.optString("code")
                val via = data.optString("via")
                val text = listOfNotNull(
                    getString(R.string.request_text),
                    code.takeIf { it.isNotBlank() }?.let { getString(R.string.request_code, it) },
                    via.takeIf { it.isNotBlank() }?.let { getString(R.string.request_via, it) },
                ).joinToString(" ")
                notifications.notify(id, ID_REQUEST, builder(CHANNEL_REQUESTS)
                    .setContentTitle(getString(R.string.request_title, name))
                    .setContentText(text)
                    .setStyle(Notification.BigTextStyle().bigText(text))
                    .setContentIntent(openApp())
                    .setAutoCancel(true)
                    .addAction(answerAction(id, "allowed", R.string.allow))
                    .addAction(answerAction(id, "blocked", R.string.block))
                    .build())
            }
            "access" -> {
                awake.acquire(3 * 60_000L) // so that a transfer survives the screen turning off
                val path = data.optString("path")
                val item = path.trimEnd('/').substringAfterLast('/')
                val text = when (data.optString("kind")) {
                    "view" -> getString(R.string.access_view, item)
                    "download", "zip" -> getString(R.string.access_download, item)
                    else -> if (item.isEmpty()) getString(R.string.access_browse_all) else getString(R.string.access_browse, item)
                }
                notifications.notify(id, ID_ACCESS, builder(CHANNEL_ACCESS)
                    .setContentTitle(name).setContentText(text).setContentIntent(openApp())
                    .setOnlyAlertOnce(true).setAutoCancel(true)
                    .addAction(answerAction(id, "blocked", R.string.block))
                    .build())
            }
        }
    }

    private fun answer(id: String, state: String) = work.execute {
        try {
            node.request("PUT", "/api/access/${Uri.encode(id)}", JSONObject().put("state", state))
            notifications.cancel(id, ID_REQUEST)
            if (state == "blocked") notifications.cancel(id, ID_ACCESS)
        } catch (e: Exception) {
            Log.w(TAG, "could not save the answer", e)
            main.post { toast(this, R.string.answer_failed) }
        }
    }

    private fun download(url: String) = work.execute {
        val id = nextDownload.incrementAndGet()
        fun show(b: Notification.Builder) = notifications.notify(id, b.build())
        awake.acquire(6 * 60 * 60_000L)
        try {
            val saved = Downloader(this, node).save(url) { name, done, total ->
                show(builder(CHANNEL_DOWNLOADS).setContentTitle(name).setOngoing(true).setOnlyAlertOnce(true)
                    .setSmallIcon(android.R.drawable.stat_sys_download)
                    .setProgress(1000, if (total > 0) (done * 1000 / total).toInt() else 0, total <= 0))
            }
            val open = Intent(Intent.ACTION_VIEW).setDataAndType(saved.uri, saved.type).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
            show(builder(CHANNEL_DOWNLOADS).setContentTitle(saved.name).setContentText(getString(R.string.saved)).setAutoCancel(true)
                .setSmallIcon(android.R.drawable.stat_sys_download_done)
                .setContentIntent(PendingIntent.getActivity(this, id, open, PendingIntent.FLAG_IMMUTABLE)))
            main.post { toast(this, getString(R.string.saved_name, saved.name)) }
        } catch (e: Exception) {
            Log.w(TAG, "download failed", e)
            show(builder(CHANNEL_DOWNLOADS).setContentTitle(getString(R.string.download_failed)).setContentText(getString(R.string.download_retry)).setAutoCancel(true))
            main.post { toast(this, R.string.download_failed) }
        } finally {
            if (awake.isHeld) awake.release()
        }
    }

    private fun channel(id: String, name: Int, importance: Int) =
        notifications.createNotificationChannel(NotificationChannel(id, getString(name), importance))

    private fun builder(channel: String) = Notification.Builder(this, channel).setSmallIcon(R.drawable.ic_notify).setColor(0xFFC8401C.toInt())

    private fun openApp(): PendingIntent =
        PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)

    private fun answerAction(id: String, state: String, label: Int): Notification.Action {
        val intent = intent(this, ACTION_ANSWER).setData(Uri.fromParts("device", id, state)).putExtra("id", id).putExtra("state", state)
        return Notification.Action.Builder(null, getString(label),
            PendingIntent.getService(this, 0, intent, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)).build()
    }

    private fun sharingNotification(): Notification = builder(CHANNEL_SHARING)
        .setContentTitle(getString(R.string.sharing_title))
        .setContentText(getString(R.string.sharing_text))
        .setContentIntent(openApp()).setOngoing(true)
        .addAction(Notification.Action.Builder(null, getString(R.string.stop),
            PendingIntent.getService(this, 0, intent(this, ACTION_STOP), PendingIntent.FLAG_IMMUTABLE)).build())
        .build()

    companion object {
        private const val CHANNEL_SHARING = "sharing"
        private const val CHANNEL_REQUESTS = "requests"
        private const val CHANNEL_ACCESS = "access"
        private const val CHANNEL_DOWNLOADS = "downloads"
        private const val ID_SHARING = 1
        private const val ID_REQUEST = 2
        private const val ID_ACCESS = 3
        private val nextDownload = java.util.concurrent.atomic.AtomicInteger(100)

        private const val ACTION_STOP = "stop"
        private const val ACTION_ANSWER = "answer"
        private const val ACTION_DOWNLOAD = "download"
        const val PREF_SHARING = "sharing"

        /** The running service, or null. Only touch it from the main thread. */
        @Volatile var current: ShareService? = null
            private set
        val node: Node? get() = current?.node

        fun prefs(context: Context) = context.getSharedPreferences("driftdrop", Context.MODE_PRIVATE)!!

        private fun intent(context: Context, action: String?) = Intent(context, ShareService::class.java).setAction(action)

        fun start(context: Context) {
            prefs(context).edit().putBoolean(PREF_SHARING, true).apply()
            context.startForegroundService(intent(context, null))
        }

        fun stop(context: Context) {
            if (current != null) context.startService(intent(context, ACTION_STOP))
        }

        fun download(context: Context, url: String) {
            context.startService(intent(context, ACTION_DOWNLOAD).setData(Uri.parse(url)))
        }
    }
}

/** Shares again after a restart or an update, if sharing was on. */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != Intent.ACTION_BOOT_COMPLETED && intent.action != Intent.ACTION_MY_PACKAGE_REPLACED) return
        if (!ShareService.prefs(context).getBoolean(ShareService.PREF_SHARING, false)) return
        try {
            ShareService.start(context)
        } catch (e: Exception) { // some phones refuse this until the app is opened
            Log.w(TAG, "could not start after boot", e)
        }
    }
}
