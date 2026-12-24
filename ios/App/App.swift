import Photos
import SwiftUI
import UserNotifications

@main
struct DriftdropApp: App {
    @Environment(\.scenePhase) private var phase
    @StateObject private var state = AppState()

    init() { Alerts.shared.setUp() }

    var body: some Scene {
        WindowGroup {
            ZStack(alignment: .bottom) {
                Color("Page").ignoresSafeArea()
                if !state.setUp {
                    Setup(state: state)
                } else if let url = state.url {
                    Page(url: url, turn: state.turn, message: $state.message).ignoresSafeArea(.container, edges: .bottom)
                } else {
                    ProgressView("Starting Driftdrop").frame(maxHeight: .infinity)
                }
                if let message = state.message {
                    Text(message).padding().background(.regularMaterial, in: RoundedRectangle(cornerRadius: 14)).padding()
                        .onTapGesture { state.message = nil }
                }
            }
            .onChange(of: phase) { state.changed(to: $0) }
        }
    }
}

@MainActor
final class AppState: ObservableObject {
    @Published var setUp = UserDefaults.standard.bool(forKey: "setup-done")
    @Published var url: URL?
    @Published var turn = 0
    @Published var message: String?
    private var background = UIBackgroundTaskIdentifier.invalid

    init() {
        #if DEBUG
        if ProcessInfo.processInfo.environment["DRIFTDROP_SKIP_SETUP"] != nil { setUp = true }
        #endif
    }

    func finishSetUp() {
        UserDefaults.standard.set(true, forKey: "setup-done")
        setUp = true
        begin()
    }

    func changed(to phase: ScenePhase) {
        switch phase {
        case .active:
            endBackground()
            // Others can reach this device only while the app is open, so don't let the screen lock.
            UIApplication.shared.isIdleTimerDisabled = setUp
            if setUp { begin() }
        case .background:
            // iOS gives a little time, enough for a small transfer to finish.
            endBackground()
            background = UIApplication.shared.beginBackgroundTask { [weak self] in self?.endBackground() }
        default: break
        }
    }

    private func endBackground() {
        guard background != .invalid else { return }
        UIApplication.shared.endBackgroundTask(background)
        background = .invalid
    }

    private func begin() {
        UIApplication.shared.isIdleTimerDisabled = true
        PickedPlaces.reopen()
        Task {
            let started = await Core.shared.ensureRunning()
            guard started || url == nil else { return }
            Alerts.shared.follow()
            url = Core.shared.ownerURL
            turn += 1
        }
    }
}

/// Explains each permission before iOS asks for it.
struct Setup: View {
    @ObservedObject var state: AppState
    @State private var photos = PhotoLibrary.allowed
    @State private var alerts = false

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 20) {
                Text("Share this device’s files").font(.largeTitle.bold())
                Text("Nearby devices with Driftdrop can ask to see your photos, videos and files. Nobody sees anything until you tap Allow for that device, and you can change your mind later.")
                step("Photos and videos", "Offers your photo library to devices you allow, without uploading or copying it.", photos) {
                    PHPhotoLibrary.requestAuthorization(for: .readWrite) { _ in
                        DispatchQueue.main.async {
                            photos = PhotoLibrary.allowed
                            if !photos { openSettings() } // iOS asks only once
                        }
                    }
                }
                step("Notifications", "Tells you when a device asks for access, and when it opens your files.", alerts) {
                    UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound]) { ok, _ in
                        DispatchQueue.main.async {
                            alerts = ok
                            if !ok { openSettings() }
                        }
                    }
                }
                Text("You can add folders and files on the next screen. iOS will also ask to find devices on your local network; Driftdrop needs that to work.")
                Text("Keep Driftdrop open while others use your files. Apple stops apps from sharing in the background.").bold()
                Button { state.finishSetUp() } label: { Text(photos ? "Start sharing" : "Continue without my photos").frame(maxWidth: .infinity) }
                    .buttonStyle(.borderedProminent).controlSize(.large)
            }
            .padding(24).frame(maxWidth: 600).frame(maxWidth: .infinity)
        }
        .tint(Color(red: 0.78, green: 0.25, blue: 0.11))
    }

    private func step(_ title: String, _ about: String, _ done: Bool, ask: @escaping () -> Void) -> some View {
        HStack(alignment: .center, spacing: 12) {
            VStack(alignment: .leading, spacing: 2) {
                Text(title).font(.headline)
                Text(about).font(.subheadline).foregroundStyle(.secondary)
            }
            Spacer()
            Button(done ? "Allowed" : "Allow", action: ask).buttonStyle(.bordered).disabled(done).accessibilityLabel("\(done ? "Allowed" : "Allow"): \(title)")
        }
    }

    private func openSettings() {
        if let url = URL(string: UIApplication.openSettingsURLString) { UIApplication.shared.open(url) }
    }
}
