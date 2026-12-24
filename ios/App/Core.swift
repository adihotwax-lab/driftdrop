import Foundation
import UIKit

/// Runs the Driftdrop Go program inside this app, and talks to its owner API.
/// It is the same program that runs on computers and Android phones.
final class Core {
    static let shared = Core()

    let key: String
    private(set) var port = 8080
    private let queue = DispatchQueue(label: "core")
    private var photosReady = false

    var ownerURL: URL { URL(string: "http://localhost:\(port)/#h=\(key)")! }
    static let documents = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask)[0]
    private static let support = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]

    private init() {
        let file = Self.support.appendingPathComponent("host-key")
        try? FileManager.default.createDirectory(at: Self.support, withIntermediateDirectories: true)
        if let saved = try? String(contentsOf: file, encoding: .utf8), saved.count >= 26 {
            key = saved
        } else {
            key = (0..<32).map { _ in String(format: "%02x", UInt8.random(in: 0...255)) }.joined()
            try? key.write(to: file, atomically: true, encoding: .utf8)
        }
    }

    /// Starts sharing, or starts it again if iOS closed its connections while the app was away.
    /// Returns whether it had to be started.
    @discardableResult
    func ensureRunning() async -> Bool {
        if await isReady() { return false }
        await withCheckedContinuation { done in
            queue.async {
                self.start()
                done.resume()
            }
        }
        for _ in 0..<100 {
            if await isReady() { break }
            try? await Task.sleep(nanoseconds: 100_000_000)
        }
        return true
    }

    private func start() {
        if !photosReady {
            photosReady = true
            let tmp = FileManager.default.temporaryDirectory.appendingPathComponent("photos").path
            PhotoLibrary.path.withCString { at in
                tmp.withCString { DriftdropPhotos(UnsafeMutablePointer(mutating: at), UnsafeMutablePointer(mutating: $0), photosList, photosExport, photosThumb) }
            }
        }
        port = Self.freePort()
        let options: [String: Any] = [
            "args": ["--no-open", "--port", "\(port)", "--name", UIDevice.current.name,
                     "--data-dir", Self.support.appendingPathComponent("node").path,
                     "--share", "Photos=\(PhotoLibrary.path)", Self.documents.path],
            "env": ["DRIFTDROP_HOST_KEY": key],
        ]
        let json = String(data: try! JSONSerialization.data(withJSONObject: options), encoding: .utf8)!
        json.withCString { DriftdropStart(UnsafeMutablePointer(mutating: $0)) }
    }

    private static func freePort() -> Int {
        DriftdropStop() // frees the port of an earlier run
        for port in 8080..<8100 {
            let s = socket(AF_INET, SOCK_STREAM, 0)
            defer { close(s) }
            var yes: Int32 = 1
            setsockopt(s, SOL_SOCKET, SO_REUSEADDR, &yes, socklen_t(MemoryLayout<Int32>.size))
            var a = sockaddr_in()
            a.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
            a.sin_family = sa_family_t(AF_INET)
            a.sin_port = in_port_t(port).bigEndian
            let ok = withUnsafePointer(to: &a) {
                $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { bind(s, $0, socklen_t(MemoryLayout<sockaddr_in>.size)) == 0 }
            }
            if ok { return port }
        }
        return 0
    }

    func request(_ method: String, _ path: String, body: [String: Any]? = nil) -> URLRequest {
        var r = URLRequest(url: URL(string: "http://localhost:\(port)\(path)")!, timeoutInterval: 5)
        r.httpMethod = method
        r.setValue("Bearer \(key)", forHTTPHeaderField: "Authorization")
        if let body {
            r.setValue("application/json", forHTTPHeaderField: "Content-Type")
            r.httpBody = try? JSONSerialization.data(withJSONObject: body)
        }
        return r
    }

    /// Returns an error to show, or nil when it worked.
    func call(_ method: String, _ path: String, body: [String: Any]? = nil) async -> String? {
        do {
            let (data, res) = try await URLSession.shared.data(for: request(method, path, body: body))
            if let code = (res as? HTTPURLResponse)?.statusCode, 200..<300 ~= code { return nil }
            let answer = try? JSONSerialization.jsonObject(with: data) as? [String: Any]
            return answer?["error"] as? String ?? "That did not work. Try again."
        } catch {
            return "Driftdrop is not answering. Try again."
        }
    }

    private func isReady() async -> Bool {
        var r = request("GET", "/api/hello")
        r.timeoutInterval = 2
        guard let (data, _) = try? await URLSession.shared.data(for: r) else { return false }
        return String(decoding: data, as: UTF8.self).contains("\"driftdrop\"")
    }
}

/// Folders and files the owner picked. iOS lets the app open them again only through a bookmark.
enum PickedPlaces {
    private static let key = "picked-places"
    private static var open: [URL] = []

    static func reopen() {
        guard open.isEmpty else { return }
        var kept: [Data] = []
        for data in UserDefaults.standard.array(forKey: key) as? [Data] ?? [] {
            var stale = false
            guard let url = try? URL(resolvingBookmarkData: data, bookmarkDataIsStale: &stale), url.startAccessingSecurityScopedResource() else { continue }
            open.append(url)
            kept.append(stale ? (try? url.bookmarkData()) ?? data : data)
        }
        UserDefaults.standard.set(kept, forKey: key)
    }

    static func share(_ urls: [URL]) async -> String? {
        for url in urls {
            guard url.startAccessingSecurityScopedResource(), let data = try? url.bookmarkData() else { return "iOS did not give access to \(url.lastPathComponent)." }
            open.append(url)
            if let problem = await Core.shared.call("POST", "/api/shares", body: ["path": url.path]) { return problem }
            UserDefaults.standard.set((UserDefaults.standard.array(forKey: key) as? [Data] ?? []) + [data], forKey: key)
        }
        return nil
    }
}
