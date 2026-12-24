package io.github.adihotwaxlab.driftdrop

import android.Manifest
import android.annotation.SuppressLint
import android.app.Activity
import android.app.AlertDialog
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.Typeface
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.PowerManager
import android.provider.Settings
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.view.ViewGroup.LayoutParams.MATCH_PARENT
import android.view.ViewGroup.LayoutParams.WRAP_CONTENT
import android.view.WindowInsets
import android.webkit.RenderProcessGoneDetail
import android.webkit.ValueCallback
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.Button
import android.widget.FrameLayout
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import android.window.OnBackInvokedDispatcher
import kotlin.concurrent.thread

fun toast(context: Context, text: Int) = Toast.makeText(context, text, Toast.LENGTH_LONG).show()
fun toast(context: Context, text: String) = Toast.makeText(context, text, Toast.LENGTH_LONG).show()

/** Asks for the permissions once, then shows Driftdrop's own page. */
class MainActivity : Activity() {
    private lateinit var root: FrameLayout
    private var web: WebView? = null
    private var fullScreen: View? = null
    private var fullScreenDone: WebChromeClient.CustomViewCallback? = null
    private var picked: ValueCallback<Array<Uri>>? = null
    private var inSetup = false
    private var loading = 0

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        root = FrameLayout(this)
        root.setOnApplyWindowInsetsListener { v, insets ->
            if (Build.VERSION.SDK_INT >= 30) {
                val i = insets.getInsets(WindowInsets.Type.systemBars() or WindowInsets.Type.displayCutout() or WindowInsets.Type.ime())
                if (fullScreen == null) v.setPadding(i.left, i.top, i.right, i.bottom) else v.setPadding(0, 0, 0, 0)
                WindowInsets.CONSUMED
            } else {
                @Suppress("DEPRECATION")
                v.setPadding(insets.systemWindowInsetLeft, insets.systemWindowInsetTop, insets.systemWindowInsetRight, insets.systemWindowInsetBottom)
                @Suppress("DEPRECATION")
                insets.consumeSystemWindowInsets()
            }
        }
        setContentView(root)
        if (Build.VERSION.SDK_INT >= 33) {
            onBackInvokedDispatcher.registerOnBackInvokedCallback(OnBackInvokedDispatcher.PRIORITY_DEFAULT) { goBack() }
        }
        val prefs = ShareService.prefs(this)
        if (prefs.getBoolean(PREF_SETUP, false)) begin() else showSetup()
    }

    override fun onResume() {
        super.onResume()
        if (inSetup) showSetup() // the person may be back from Settings
        web?.onResume()
    }

    override fun onPause() {
        web?.onPause()
        super.onPause()
    }

    override fun onDestroy() {
        loading++
        web?.destroy()
        super.onDestroy()
    }

    @SuppressLint("GestureBackNavigation") // newer versions use the callback set in onCreate
    @Deprecated("Used before Android 13")
    override fun onBackPressed() = goBack()

    private fun goBack() {
        val w = web
        when {
            fullScreen != null -> leaveFullScreen()
            w != null && w.canGoBack() -> w.goBack()
            else -> moveTaskToBack(true)
        }
    }

    // Setup

    private fun showSetup() {
        inSetup = true
        val list = column(24)
        list.addView(text(R.string.setup_title, 28f, bold = true))
        list.addView(text(R.string.setup_text, 17f, top = 8, bottom = 12))
        val files = Node.canReadFiles(this)
        list.addView(step(R.string.setup_files, R.string.setup_files_text, files, ::askForFiles))
        if (Build.VERSION.SDK_INT >= 33) {
            val on = checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED
            list.addView(step(R.string.setup_notify, R.string.setup_notify_text, on, ::askForNotifications))
        }
        val battery = getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(packageName)
        list.addView(step(R.string.setup_battery, R.string.setup_battery_text, battery, ::askForBattery))
        list.addView(button(if (files) R.string.setup_start else R.string.setup_start_anyway) {
            ShareService.prefs(this).edit().putBoolean(PREF_SETUP, true).apply()
            inSetup = false
            begin()
        }, params(top = 28))
        show(ScrollView(this).apply { isFillViewport = true; addView(list) })
    }

    private fun step(title: Int, about: Int, done: Boolean, ask: () -> Unit) = LinearLayout(this).apply {
        gravity = Gravity.CENTER_VERTICAL
        setPadding(0, dp(16), 0, 0)
        addView(column(0).apply {
            addView(text(title, 18f, bold = true))
            addView(text(about, 15f))
        }, LinearLayout.LayoutParams(0, WRAP_CONTENT, 1f).apply { marginEnd = dp(12) })
        addView(button(if (done) R.string.setup_done else R.string.setup_allow) { ask() }.apply { isEnabled = !done; contentDescription = "$text: ${getString(title)}" })
    }

    private fun askForFiles() {
        if (Build.VERSION.SDK_INT < 30) {
            return requestPermissions(arrayOf(Manifest.permission.READ_EXTERNAL_STORAGE, Manifest.permission.WRITE_EXTERNAL_STORAGE), 1)
        }
        val app = Uri.fromParts("package", packageName, null)
        openFirst(Intent(Settings.ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION, app), Intent(Settings.ACTION_MANAGE_ALL_FILES_ACCESS_PERMISSION))
    }

    private fun askForNotifications() {
        if (Build.VERSION.SDK_INT < 33) return
        // Android stops showing its question after two refusals.
        val asked = ShareService.prefs(this).getInt(PREF_ASKED, 0)
        ShareService.prefs(this).edit().putInt(PREF_ASKED, asked + 1).apply()
        if (asked < 2) requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), 2)
        else openFirst(Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, packageName))
    }

    @SuppressLint("BatteryLife") // sharing while the screen is off is what the app is for
    private fun askForBattery() = openFirst(
        Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, Uri.fromParts("package", packageName, null)),
        Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS),
    )

    private fun openFirst(vararg intents: Intent) {
        for (i in intents) try {
            return startActivity(i)
        } catch (_: ActivityNotFoundException) {
        }
        toast(this, R.string.no_app)
    }

    override fun onRequestPermissionsResult(code: Int, permissions: Array<out String>, results: IntArray) {
        if (inSetup) showSetup()
        if (code == ASK_HOTSPOT && results.isNotEmpty()) {
            if (results.any { it == PackageManager.PERMISSION_GRANTED }) startHotspot() else hotspotFailed()
        }
    }

    // The page

    private fun begin() {
        ShareService.start(this)
        show(FrameLayout(this).apply {
            addView(text(R.string.starting, 18f), FrameLayout.LayoutParams(WRAP_CONTENT, WRAP_CONTENT, Gravity.CENTER))
        })
        val turn = ++loading
        thread {
            for (i in 0 until 150) {
                if (turn != loading) return@thread
                val node = ShareService.node
                if (node != null && node.ready()) {
                    runOnUiThread { if (turn == loading) showPage(node.ownerUrl) }
                    return@thread
                }
                Thread.sleep(200)
            }
            runOnUiThread { if (turn == loading) toast(this, R.string.start_failed) }
        }
    }

    @SuppressLint("SetJavaScriptEnabled")
    private fun showPage(url: String) {
        web?.destroy()
        val w = WebView(this)
        web = w
        w.setBackgroundColor(getColor(R.color.page))
        w.settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = true
            allowFileAccess = false
            allowContentAccess = false
            mediaPlaybackRequiresUserGesture = false
        }
        val home = Uri.parse(url)
        w.webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                val u = request.url
                if (u.scheme == home.scheme && u.authority == home.authority) return false
                if (u.scheme == "http" || u.scheme == "https") openFirst(Intent(Intent.ACTION_VIEW, u))
                return true
            }

            override fun onRenderProcessGone(view: WebView, detail: RenderProcessGoneDetail): Boolean {
                (view.parent as? ViewGroup)?.removeView(view)
                view.destroy()
                if (web === view) { web = null; begin() }
                return true
            }
        }
        w.webChromeClient = object : WebChromeClient() {
            override fun onShowFileChooser(view: WebView, done: ValueCallback<Array<Uri>>, params: FileChooserParams): Boolean {
                picked?.onReceiveValue(null)
                picked = done
                val pick = Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("*/*")
                    .putExtra(Intent.EXTRA_ALLOW_MULTIPLE, params.mode == FileChooserParams.MODE_OPEN_MULTIPLE)
                try {
                    @Suppress("DEPRECATION") startActivityForResult(pick, ASK_FILES)
                } catch (_: ActivityNotFoundException) {
                    picked = null
                    toast(this@MainActivity, R.string.no_app)
                    return false
                }
                return true
            }

            override fun onShowCustomView(view: View, done: CustomViewCallback) {
                fullScreen = view
                fullScreenDone = done
                root.addView(view, FrameLayout.LayoutParams(MATCH_PARENT, MATCH_PARENT))
                bars(false)
            }

            override fun onHideCustomView() = leaveFullScreen()
        }
        w.setDownloadListener { link, _, _, _, _ ->
            toast(this, R.string.downloading)
            ShareService.download(this, link)
        }

        val bar = LinearLayout(this).apply {
            gravity = Gravity.CENTER
            addView(button(R.string.hotspot, quiet = true) { askForHotspot() }, LinearLayout.LayoutParams(0, WRAP_CONTENT, 1f))
            addView(button(R.string.stop, quiet = true) {
                ShareService.stop(this@MainActivity)
                finishAndRemoveTask()
            })
        }
        show(column(0).apply {
            addView(w, LinearLayout.LayoutParams(MATCH_PARENT, 0, 1f))
            addView(bar, LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT))
        })
        w.loadUrl(url)
    }

    @Deprecated("The replacement needs a support library")
    override fun onActivityResult(request: Int, result: Int, data: Intent?) {
        if (request != ASK_FILES) return
        val uris = when {
            result != RESULT_OK || data == null -> null
            data.clipData != null -> data.clipData!!.let { c -> Array(c.itemCount) { c.getItemAt(it).uri } }
            else -> data.data?.let { arrayOf(it) }
        }
        picked?.onReceiveValue(uris)
        picked = null
    }

    private fun leaveFullScreen() {
        val v = fullScreen ?: return
        fullScreen = null
        root.removeView(v)
        fullScreenDone?.onCustomViewHidden()
        fullScreenDone = null
        bars(true)
    }

    private fun bars(visible: Boolean) {
        if (Build.VERSION.SDK_INT >= 30) {
            window.insetsController?.run { if (visible) show(WindowInsets.Type.systemBars()) else hide(WindowInsets.Type.systemBars()) }
        } else {
            @Suppress("DEPRECATION")
            window.decorView.systemUiVisibility = if (visible) 0 else View.SYSTEM_UI_FLAG_FULLSCREEN or View.SYSTEM_UI_FLAG_HIDE_NAVIGATION or View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY
        }
        root.requestApplyInsets()
    }

    // Hotspot

    private fun askForHotspot() {
        val need = if (Build.VERSION.SDK_INT >= 33) arrayOf(Manifest.permission.NEARBY_WIFI_DEVICES)
        else arrayOf(Manifest.permission.ACCESS_FINE_LOCATION, Manifest.permission.ACCESS_COARSE_LOCATION)
        if (checkSelfPermission(need[0]) == PackageManager.PERMISSION_GRANTED) startHotspot() else requestPermissions(need, ASK_HOTSPOT)
    }

    private fun startHotspot() = Hotspot.start(this, { d -> if (!isDestroyed) showHotspot(d) }, { if (!isDestroyed) hotspotFailed() })

    private fun showHotspot(d: Hotspot.Details) {
        val side = dp(230)
        val content = column(24).apply {
            gravity = Gravity.CENTER_HORIZONTAL
            addView(ImageView(this@MainActivity).apply { setImageBitmap(Hotspot.qr(d)); contentDescription = getString(R.string.hotspot_title) }, LinearLayout.LayoutParams(side, side))
            addView(text(getString(R.string.hotspot_name, d.name), 17f, bold = true, top = 14).apply { setTextIsSelectable(true) })
            addView(text(getString(R.string.hotspot_password, d.password), 17f, bold = true).apply { setTextIsSelectable(true) })
            addView(text(R.string.hotspot_text, 15f, top = 10))
        }
        AlertDialog.Builder(this).setTitle(R.string.hotspot_title)
            .setView(ScrollView(this).apply { addView(content) })
            .setPositiveButton(R.string.close, null)
            .setNegativeButton(R.string.hotspot_off) { _, _ -> Hotspot.stop() }
            .show()
    }

    private fun hotspotFailed() {
        AlertDialog.Builder(this).setMessage(R.string.hotspot_failed)
            .setPositiveButton(R.string.hotspot_settings) { _, _ -> openFirst(Intent(Settings.ACTION_WIRELESS_SETTINGS)) }
            .setNegativeButton(R.string.close, null).show()
    }

    // Small view helpers

    private fun show(v: View) {
        root.removeAllViews()
        root.addView(v, FrameLayout.LayoutParams(MATCH_PARENT, MATCH_PARENT))
    }

    private fun dp(n: Int) = (n * resources.displayMetrics.density).toInt()

    private fun column(padding: Int) = LinearLayout(this).apply {
        orientation = LinearLayout.VERTICAL
        setPadding(dp(padding), dp(padding), dp(padding), dp(padding))
    }

    private fun params(top: Int) = LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT).apply { topMargin = dp(top) }

    private fun text(id: Int, size: Float, bold: Boolean = false, top: Int = 0, bottom: Int = 0) = text(getString(id), size, bold, top, bottom)

    private fun text(s: String, size: Float, bold: Boolean = false, top: Int = 0, bottom: Int = 0) = TextView(this).apply {
        text = s
        textSize = size
        if (bold) {
            typeface = Typeface.DEFAULT_BOLD
            setTextColor(getColor(R.color.ink))
        }
        setPadding(0, dp(top), 0, dp(bottom))
    }

    private fun button(label: Int, quiet: Boolean = false, onClick: () -> Unit) =
        Button(this, null, if (quiet) android.R.attr.borderlessButtonStyle else android.R.attr.buttonStyle).apply {
            setText(label)
            isAllCaps = false
            textSize = 16f
            setOnClickListener { onClick() }
        }

    companion object {
        private const val PREF_SETUP = "setup-done"
        private const val PREF_ASKED = "asked-notifications"
        private const val ASK_FILES = 10
        private const val ASK_HOTSPOT = 11
    }
}
