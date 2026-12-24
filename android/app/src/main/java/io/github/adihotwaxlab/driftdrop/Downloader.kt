package io.github.adihotwaxlab.driftdrop

import android.content.ContentValues
import android.content.Context
import android.media.MediaScannerConnection
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.provider.MediaStore
import android.webkit.MimeTypeMap
import java.io.File
import java.io.IOException
import java.io.OutputStream
import java.net.HttpURLConnection
import java.net.URLDecoder

/**
 * Saves a file into Download/Driftdrop. Android's own download manager is no use here: it
 * waits for a network with internet access.
 */
class Downloader(private val context: Context, private val node: Node) {
    class Saved(val name: String, val type: String, val uri: Uri)

    fun save(url: String, progress: (name: String, done: Long, total: Long) -> Unit): Saved {
        val uri = Uri.parse(url)
        if (uri.host != "localhost" && uri.host != "127.0.0.1") throw IOException("only files from this app can be saved")
        val path = uri.encodedPath + (uri.encodedQuery?.let { "?$it" } ?: "")

        var c = connect(path, 0, null)
        val name = fileName(c)
        val type = MimeTypeMap.getSingleton().getMimeTypeFromExtension(name.substringAfterLast('.', "").lowercase()) ?: "application/octet-stream"
        val total = c.contentLengthLong
        val version = c.getHeaderField("ETag") ?: c.getHeaderField("Last-Modified")
        val target = Target(name, type)
        try {
            var done = 0L
            var shown = 0L
            target.stream.use { out ->
                val buffer = ByteArray(256 * 1024)
                var tries = 0
                while (true) {
                    try {
                        c.inputStream.use { input ->
                            while (true) {
                                val n = input.read(buffer)
                                if (n < 0) break
                                out.write(buffer, 0, n)
                                done += n
                                tries = 0
                                val now = System.currentTimeMillis()
                                if (now - shown > 700) { shown = now; progress(name, done, total) }
                            }
                        }
                        if (total >= 0 && done < total) throw IOException("the connection ended early")
                        break
                    } catch (e: IOException) {
                        // Carry on where it stopped, but only if the file is still the same one.
                        if (total < 0 || version == null || ++tries > 6) throw e
                        Thread.sleep(minOf(1000L shl tries, 15_000L))
                        c = try { connect(path, done, version) } catch (again: IOException) { if (tries >= 6) throw again else continue }
                    }
                }
            }
            return Saved(name, type, target.finish())
        } catch (e: Throwable) {
            target.discard()
            throw e
        } finally {
            c.disconnect()
        }
    }

    private fun connect(path: String, from: Long, version: String?): HttpURLConnection {
        val c = node.open("GET", path, readTimeout = 60_000)
        c.setRequestProperty("Accept-Encoding", "identity")
        if (from > 0) {
            c.setRequestProperty("Range", "bytes=$from-")
            c.setRequestProperty("If-Range", version)
        }
        val wanted = if (from > 0) 206 else 200
        if (c.responseCode != wanted) {
            c.disconnect()
            throw IOException("answer ${c.responseCode} instead of $wanted")
        }
        return c
    }

    private fun fileName(c: HttpURLConnection): String {
        val header = c.getHeaderField("Content-Disposition") ?: ""
        val encoded = Regex("""filename\*=(?:utf-8|UTF-8)''([^;]+)""").find(header)?.groupValues?.get(1)
        val plain = Regex("filename=\"((?:[^\"\\\\]|\\\\.)*)\"|filename=([^;]+)").find(header)?.let { m -> m.groupValues[1].replace(Regex("\\\\(.)"), "$1").ifEmpty { m.groupValues[2] } }
        val name = encoded?.let { URLDecoder.decode(it.replace("+", "%2B"), "UTF-8") } ?: plain ?: "file"
        return name.substringAfterLast('/').substringAfterLast('\\').trim().trimStart('.').ifEmpty { "file" }
    }

    /** A new file in Download/Driftdrop. The system renames it if the name is taken. */
    private inner class Target(name: String, type: String) {
        private var file: File? = null
        private var uri: Uri? = null
        val stream: OutputStream

        init {
            if (Build.VERSION.SDK_INT >= 29) {
                val u = context.contentResolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, ContentValues().apply {
                    put(MediaStore.MediaColumns.DISPLAY_NAME, name)
                    put(MediaStore.MediaColumns.MIME_TYPE, type)
                    put(MediaStore.MediaColumns.RELATIVE_PATH, "${Environment.DIRECTORY_DOWNLOADS}/Driftdrop")
                    put(MediaStore.MediaColumns.IS_PENDING, 1)
                }) ?: throw IOException("could not create the file")
                uri = u
                stream = context.contentResolver.openOutputStream(u) ?: throw IOException("could not open the file")
            } else {
                val dir = File(Node.downloads(), "Driftdrop").apply { mkdirs() }
                val dot = name.lastIndexOf('.').takeIf { it > 0 } ?: name.length
                var f = File(dir, name)
                var i = 1
                while (!f.createNewFile()) f = File(dir, "${name.substring(0, dot)} (${i++})${name.substring(dot)}")
                file = f
                stream = f.outputStream()
            }
        }

        fun finish(): Uri {
            uri?.let {
                context.contentResolver.update(it, ContentValues().apply { put(MediaStore.MediaColumns.IS_PENDING, 0) }, null, null)
                return it
            }
            // Before Android 10, a content address for the file comes from the media scanner.
            val done = java.util.concurrent.CountDownLatch(1)
            var found: Uri? = null
            MediaScannerConnection.scanFile(context, arrayOf(file!!.path), null) { _, u -> found = u; done.countDown() }
            done.await(10, java.util.concurrent.TimeUnit.SECONDS)
            return found ?: Uri.fromFile(file)
        }

        fun discard() {
            uri?.let { context.contentResolver.delete(it, null, null) }
            file?.delete()
        }
    }
}
