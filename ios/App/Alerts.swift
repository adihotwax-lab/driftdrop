import Foundation
import UserNotifications

/// Tells the owner when a device asks for access and when it opens something.
final class Alerts: NSObject, UNUserNotificationCenterDelegate {
    static let shared = Alerts()
    private var task: Task<Void, Never>?

    func setUp() {
        let center = UNUserNotificationCenter.current()
        center.delegate = self
        let allow = UNNotificationAction(identifier: "allowed", title: "Allow", options: [.authenticationRequired])
        let block = UNNotificationAction(identifier: "blocked", title: "Block", options: [.destructive])
        center.setNotificationCategories([
            UNNotificationCategory(identifier: "request", actions: [allow, block], intentIdentifiers: []),
            UNNotificationCategory(identifier: "access", actions: [block], intentIdentifiers: []),
        ])
    }

    func follow() {
        task?.cancel()
        task = Task {
            while !Task.isCancelled {
                var r = Core.shared.request("GET", "/api/events")
                r.timeoutInterval = 60 // the program sends a sign of life every 20 seconds
                if let (bytes, _) = try? await URLSession.shared.bytes(for: r) {
                    var event = ""
                    do {
                        for try await line in bytes.lines {
                            if line.hasPrefix("event:") {
                                event = line.dropFirst(6).trimmingCharacters(in: .whitespaces)
                            } else if line.hasPrefix("data:"), let data = try? JSONSerialization.jsonObject(with: Data(line.dropFirst(5).utf8)) as? [String: Any] {
                                show(event, data)
                            }
                        }
                    } catch {}
                }
                try? await Task.sleep(nanoseconds: 1_000_000_000)
            }
        }
    }

    private func show(_ event: String, _ data: [String: Any]) {
        guard let id = data["id"] as? String else { return }
        let name = data["name"] as? String ?? "A device"
        let content = UNMutableNotificationContent()
        content.categoryIdentifier = event
        content.userInfo = ["id": id]
        content.threadIdentifier = id
        switch event {
        case "request":
            content.title = "\(name) wants to see your files"
            var text = "You only need to answer once, and you can change it later."
            if let code = data["code"] as? String, !code.isEmpty { text += " Both devices should show \(code)." }
            if let via = data["via"] as? String, !via.isEmpty { text += " It is connecting through \(via)." }
            content.body = text
            content.sound = .default
        case "access":
            let item = (data["path"] as? String ?? "").split(separator: "/").last.map(String.init) ?? ""
            content.title = name
            switch data["kind"] as? String {
            case "view": content.body = "Opened \(item)"
            case "download", "zip": content.body = "Downloaded \(item.isEmpty ? "everything you share" : item)"
            default: content.body = "Looked through your shared folders"
            }
        default: return
        }
        UNUserNotificationCenter.current().add(UNNotificationRequest(identifier: "\(event)-\(id)", content: content, trigger: nil))
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification) async -> UNNotificationPresentationOptions {
        [.banner, .list, .sound]
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
        guard ["allowed", "blocked"].contains(response.actionIdentifier), let id = response.notification.request.content.userInfo["id"] as? String,
              let path = id.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) else { return }
        await Core.shared.ensureRunning()
        _ = await Core.shared.call("PUT", "/api/access/\(path)", body: ["state": response.actionIdentifier])
    }
}
