package io.github.adihotwaxlab.driftdrop

import android.annotation.SuppressLint
import android.content.Context
import android.graphics.Bitmap
import android.net.wifi.WifiManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import com.google.zxing.BarcodeFormat
import com.google.zxing.EncodeHintType
import com.google.zxing.qrcode.QRCodeWriter

/** A hotspot that this phone creates for nearby devices. It needs no internet and gives none. */
object Hotspot {
    class Details(val name: String, val password: String)

    private var reservation: WifiManager.LocalOnlyHotspotReservation? = null
    var details: Details? = null
        private set

    @SuppressLint("MissingPermission") // MainActivity asks first, and a refusal ends in onFailed
    fun start(context: Context, onReady: (Details) -> Unit, onFailed: () -> Unit) {
        details?.let { return onReady(it) }
        val wifi = context.applicationContext.getSystemService(WifiManager::class.java)
        try {
            wifi.startLocalOnlyHotspot(object : WifiManager.LocalOnlyHotspotCallback() {
                override fun onStarted(r: WifiManager.LocalOnlyHotspotReservation) {
                    val d = read(r)
                    if (d == null) {
                        r.close()
                        return onFailed()
                    }
                    reservation = r
                    details = d
                    onReady(d)
                }

                override fun onStopped() = clear()
                override fun onFailed(reason: Int) = onFailed()
            }, Handler(Looper.getMainLooper()))
        } catch (e: Exception) { // location is off, or the phone's own hotspot is on
            onFailed()
        }
    }

    fun stop() {
        reservation?.close()
        clear()
    }

    private fun clear() {
        reservation = null
        details = null
    }

    @Suppress("DEPRECATION")
    private fun read(r: WifiManager.LocalOnlyHotspotReservation): Details? {
        if (Build.VERSION.SDK_INT >= 30) {
            val c = r.softApConfiguration
            val name = (if (Build.VERSION.SDK_INT >= 33) c.wifiSsid?.toString() else c.ssid)?.removeSurrounding("\"") ?: return null
            return Details(name, c.passphrase ?: "")
        }
        val c = r.wifiConfiguration ?: return null
        return Details(c.SSID.removeSurrounding("\""), c.preSharedKey?.removeSurrounding("\"") ?: "")
    }

    /** The code that phone cameras understand as "join this Wi-Fi". */
    fun qr(d: Details): Bitmap {
        fun esc(s: String) = s.replace(Regex("""([\\;,:"])"""), "\\\\$1")
        val kind = if (d.password.isEmpty()) "T:nopass" else "T:WPA;P:${esc(d.password)}"
        val m = QRCodeWriter().encode("WIFI:S:${esc(d.name)};$kind;;", BarcodeFormat.QR_CODE, 0, 0, mapOf(EncodeHintType.MARGIN to 3))
        val scale = 12
        val size = m.width * scale
        val pixels = IntArray(size * size) { if (m[it % size / scale, it / size / scale]) 0xFF14282F.toInt() else 0xFFFFFFFF.toInt() }
        return Bitmap.createBitmap(pixels, size, size, Bitmap.Config.ARGB_8888)
    }
}
