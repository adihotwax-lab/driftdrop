import SwiftUI
import UniformTypeIdentifiers
import WebKit

/// Driftdrop's own page, with the parts that a web page can't do on iOS.
struct Page: UIViewRepresentable {
    let url: URL
    let turn: Int // changes when the program was started again
    @Binding var message: String?

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    func makeUIView(context: Context) -> WKWebView {
        let config = WKWebViewConfiguration()
        config.allowsInlineMediaPlayback = true
        config.mediaTypesRequiringUserActionForPlayback = []
        let web = WKWebView(frame: .zero, configuration: config)
        web.isOpaque = false
        web.backgroundColor = UIColor(named: "Page")
        web.scrollView.backgroundColor = UIColor(named: "Page")
        web.allowsBackForwardNavigationGestures = true
        web.navigationDelegate = context.coordinator
        web.uiDelegate = context.coordinator
        context.coordinator.web = web
        return web
    }

    func updateUIView(_ web: WKWebView, context: Context) {
        context.coordinator.page = self
        guard context.coordinator.turn != turn else { return }
        context.coordinator.turn = turn
        web.load(URLRequest(url: url))
    }

    final class Coordinator: NSObject, WKNavigationDelegate, WKUIDelegate, WKDownloadDelegate, UIDocumentPickerDelegate {
        var page: Page
        var turn = -1
        weak var web: WKWebView?
        private var saving: [ObjectIdentifier: URL] = [:]

        init(_ page: Page) { self.page = page }

        func webView(_ web: WKWebView, decidePolicyFor action: WKNavigationAction) async -> WKNavigationActionPolicy {
            guard let url = action.request.url else { return .cancel }
            if url.scheme == "driftdrop" {
                pick()
                return .cancel
            }
            guard url.host == page.url.host, url.port == page.url.port else {
                if url.scheme == "http" || url.scheme == "https" { await UIApplication.shared.open(url) }
                return .cancel
            }
            return action.shouldPerformDownload ? .download : .allow
        }

        func webView(_ web: WKWebView, decidePolicyFor response: WKNavigationResponse) async -> WKNavigationResponsePolicy {
            let disposition = (response.response as? HTTPURLResponse)?.value(forHTTPHeaderField: "Content-Disposition") ?? ""
            return disposition.hasPrefix("attachment") || !response.canShowMIMEType ? .download : .allow
        }

        // The page opens PDFs in a new tab. Show them here instead; swiping goes back.
        func webView(_ web: WKWebView, createWebViewWith config: WKWebViewConfiguration, for action: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
            web.load(action.request)
            return nil
        }

        func webViewWebContentProcessDidTerminate(_ web: WKWebView) { web.load(URLRequest(url: page.url)) }

        // Downloads

        func webView(_ web: WKWebView, navigationAction: WKNavigationAction, didBecome download: WKDownload) { download.delegate = self }
        func webView(_ web: WKWebView, navigationResponse: WKNavigationResponse, didBecome download: WKDownload) { download.delegate = self }

        func download(_ download: WKDownload, decideDestinationUsing response: URLResponse, suggestedFilename: String) async -> URL? {
            let name = suggestedFilename as NSString
            var file = Core.documents.appendingPathComponent(suggestedFilename)
            var n = 1
            while FileManager.default.fileExists(atPath: file.path) || saving.values.contains(file) {
                let ext = name.pathExtension.isEmpty ? "" : ".\(name.pathExtension)"
                file = Core.documents.appendingPathComponent("\(name.deletingPathExtension) (\(n))\(ext)")
                n += 1
            }
            saving[ObjectIdentifier(download)] = file
            page.message = "Downloading \(suggestedFilename)"
            return file
        }

        func downloadDidFinish(_ download: WKDownload) {
            guard let file = saving.removeValue(forKey: ObjectIdentifier(download)) else { return }
            page.message = nil
            // The system's sheet offers Save Image, Save to Files, AirDrop and other apps.
            let sheet = UIActivityViewController(activityItems: [file], applicationActivities: nil)
            present(sheet)
        }

        func download(_ download: WKDownload, didFailWithError error: Error, resumeData: Data?) {
            if let file = saving.removeValue(forKey: ObjectIdentifier(download)) { try? FileManager.default.removeItem(at: file) }
            page.message = "The download did not finish. Check that both devices are still connected, then try again."
        }

        // Sharing more

        private func pick() {
            let picker = UIDocumentPickerViewController(forOpeningContentTypes: [.folder, .item])
            picker.allowsMultipleSelection = true
            picker.delegate = self
            present(picker)
        }

        func documentPicker(_ controller: UIDocumentPickerViewController, didPickDocumentsAt urls: [URL]) {
            Task { @MainActor in page.message = await PickedPlaces.share(urls) }
        }

        private func present(_ controller: UIViewController) {
            guard var top = web?.window?.rootViewController else { return }
            while let next = top.presentedViewController { top = next }
            if let pop = controller.popoverPresentationController { // iPads need to know where from
                pop.sourceView = web
                pop.sourceRect = CGRect(x: web!.bounds.midX, y: web!.bounds.maxY - 40, width: 1, height: 1)
            }
            top.present(controller, animated: true)
        }
    }
}
