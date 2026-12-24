package io.github.adihotwaxlab.driftdrop

import android.content.Context
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.os.Build
import android.os.Environment
import android.provider.Settings
import android.util.Log
import org.json.JSONObject
import java.io.File
import java.net.HttpURLConnection
import java.net.Inet4Address
import java.net.InetSocketAddress
import java.net.NetworkInterface
import java.net.ServerSocket
import java.net.URL
import java.security.SecureRandom

const val TAG = "Driftdrop"

/** Runs the Driftdrop Go program, the same one that runs on computers, and talks to it. */
class Node(private val context: Context) {
    private val dataDir = File(context.filesDir, "node").apply { mkdirs() }
    private val addressesFile = File(context.filesDir, "addresses")
    private val networksFile = File(context.filesDir, "networks")

    val key: String = File(context.filesDir, "host-key").let { f ->
        if (f.length() < 26) f.writeText(randomKey())
        f.readText()
    }

    @Volatile var port = 0
        private set
    private var process: Process? = null

    val ownerUrl get() = "http://localhost:$port/#h=$key"

    /** Runs until the program ends or [stop] is called. */
    fun run() {
        writeAddresses()
        val libs = context.applicationInfo.nativeLibraryDir
        port = freePort()
        val inbox = File(downloads(), "Driftdrop")
        val folder = if (canReadFiles(context) && (inbox.isDirectory || inbox.mkdirs())) inbox
        else File(context.getExternalFilesDir(null) ?: context.filesDir, "Driftdrop").apply { mkdirs() }

        val command = mutableListOf(
            "$libs/libdriftdrop.so", "--no-open", "--port", "$port", "--name", deviceName(context),
            "--data-dir", dataDir.path, "--addresses-file", addressesFile.path,
        )
        for ((label, dir) in sharedFolders(context)) command += listOf("--share", "$label=${dir.path}")
        command += folder.path

        val p = ProcessBuilder(command).redirectErrorStream(true).directory(dataDir).apply {
            environment()["DRIFTDROP_HOST_KEY"] = key
            environment()["DRIFTDROP_CLOUDFLARED"] = "$libs/libcloudflared.so"
            environment()["DRIFTDROP_NETWORKS"] = networksFile.path
            environment()["HOME"] = dataDir.path
            environment()["TMPDIR"] = context.cacheDir.path
        }.start()
        process = p
        // The output holds the password and the owner link, so only errors are logged.
        p.inputStream.bufferedReader().forEachLine { if (it.startsWith("driftdrop:") || it.startsWith("panic")) Log.e(TAG, it) }
        Log.i(TAG, "program ended with ${p.waitFor()}")
    }

    fun stop() {
        process?.destroy()
        process = null
    }

    fun ready(): Boolean = try {
        port != 0 && request("GET", "/api/hello").getString("app") == "driftdrop"
    } catch (e: Exception) {
        false
    }

    fun open(method: String, path: String, body: JSONObject? = null, readTimeout: Int = 10_000): HttpURLConnection {
        val c = URL("http://127.0.0.1:$port$path").openConnection() as HttpURLConnection
        c.requestMethod = method
        c.connectTimeout = 3_000
        c.readTimeout = readTimeout
        c.setRequestProperty("Authorization", "Bearer $key")
        if (body != null) {
            c.doOutput = true
            c.setRequestProperty("Content-Type", "application/json")
            c.outputStream.use { it.write(body.toString().toByteArray()) }
        }
        return c
    }

    fun request(method: String, path: String, body: JSONObject? = null): JSONObject {
        val c = open(method, path, body)
        try {
            if (c.responseCode !in 200..299) throw java.io.IOException("$method ${path.substringBefore('?')}: ${c.responseCode}")
            val text = c.inputStream.bufferedReader().readText()
            return if (text.isBlank()) JSONObject() else JSONObject(text)
        } finally {
            c.disconnect()
        }
    }

    /**
     * Android does not let the Go program list network addresses, so write them to a file.
     * The second file maps each address to its Android network. Without it, connections to a
     * Wi-Fi network that has no internet would leave over mobile data.
     */
    @Synchronized
    fun writeAddresses(): Boolean {
        val cm = context.getSystemService(ConnectivityManager::class.java)
        val handles = HashMap<String, Long>()
        val skip = HashSet<String>()
        @Suppress("DEPRECATION")
        for (n in cm.allNetworks) {
            val name = cm.getLinkProperties(n)?.interfaceName ?: continue
            val caps = cm.getNetworkCapabilities(n) ?: continue
            if (caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) || caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) skip += name
            else handles[name] = n.networkHandle
        }
        val addresses = StringBuilder()
        val networks = StringBuilder()
        for (i in NetworkInterface.getNetworkInterfaces() ?: return false) {
            if (!i.isUp || i.isLoopback || i.name in skip || NOT_NEARBY.any { i.name.startsWith(it) }) continue
            for (a in i.interfaceAddresses) {
                val ip = a.address as? Inet4Address ?: continue
                if (ip.isLinkLocalAddress) continue
                addresses.append(ip.hostAddress).append(' ').append(a.broadcast?.hostAddress ?: "255.255.255.255").append('\n')
                handles[i.name]?.let { networks.append("${ip.hostAddress}/${a.networkPrefixLength} $it\n") }
            }
        }
        // Networks first: the program must never see an address without its network.
        replace(networksFile, networks.toString())
        replace(addressesFile, addresses.toString())
        return addresses.isNotEmpty()
    }

    private fun replace(file: File, text: String) {
        if (file.exists() && file.readText() == text) return
        val tmp = File(file.path + ".tmp")
        tmp.writeText(text)
        tmp.renameTo(file)
    }

    private fun freePort(): Int {
        for (p in 8080..8099) {
            try {
                ServerSocket().use { it.reuseAddress = true; it.bind(InetSocketAddress(p)) }
                return p
            } catch (_: java.io.IOException) {
            }
        }
        return ServerSocket(0).use { it.localPort }
    }

    companion object {
        private val NOT_NEARBY = listOf("rmnet", "ccmni", "dummy", "tun", "ppp", "v4-", "clat", "ifb", "radio", "ipsec", "seth", "pdp")

        private fun randomKey(): String {
            val bytes = ByteArray(24).also { SecureRandom().nextBytes(it) }
            return bytes.joinToString("") { "%02x".format(it) }
        }

        fun deviceName(context: Context): String =
            Settings.Global.getString(context.contentResolver, Settings.Global.DEVICE_NAME)?.takeIf { it.isNotBlank() } ?: Build.MODEL

        fun downloads(): File = Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS)

        fun canReadFiles(context: Context): Boolean =
            if (Build.VERSION.SDK_INT >= 30) Environment.isExternalStorageManager()
            else context.checkSelfPermission(android.Manifest.permission.WRITE_EXTERNAL_STORAGE) == android.content.pm.PackageManager.PERMISSION_GRANTED

        /** Folders offered to other devices by default. The owner can turn each one off. */
        fun sharedFolders(context: Context): List<Pair<String, File>> {
            if (!canReadFiles(context)) return emptyList()
            val main = Environment.getExternalStorageDirectory()
            val found = mutableListOf(
                "Camera" to File(main, Environment.DIRECTORY_DCIM),
                "Pictures" to File(main, Environment.DIRECTORY_PICTURES),
                "Videos" to File(main, Environment.DIRECTORY_MOVIES),
                "Music" to File(main, Environment.DIRECTORY_MUSIC),
                "Documents" to File(main, Environment.DIRECTORY_DOCUMENTS),
                "Downloads" to File(main, Environment.DIRECTORY_DOWNLOADS),
                "WhatsApp" to File(main, "Android/media/com.whatsapp/WhatsApp/Media"),
            )
            // Each removable card reports <card>/Android/data/<app>/files.
            context.getExternalFilesDirs(null).drop(1).filterNotNull().forEachIndexed { i, d ->
                val card = d.path.substringBefore("/Android/data/")
                found += (if (i == 0) "SD card" else "SD card ${i + 1}") to File(card)
            }
            return found.filter { it.second.isDirectory }
        }
    }
}
