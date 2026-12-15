// Averion P2Pool Worker: a macOS menu bar app. It runs the bundled
// `averion-p2pool worker` program and shows its status from the worker's
// local page (http://127.0.0.1:18992), with Pause/Resume and Start at login.
import AppKit
import ServiceManagement
import SwiftUI

let workerURL = URL(string: "http://127.0.0.1:18992/")!

struct HashStats: Decodable { let hashrate: Double? }
struct FleetRules: Decodable {
    let schedule_on: Bool?; let start: String?; let end: String?
    let pause_on_battery: Bool?; let idle_only: Bool?; let idle_minutes: Int?; let threads: Int?
}
struct WorkerStatus: Decodable {
    let version: String?
    let host: String?
    let paired: Bool?
    let host_ok: Bool?
    let waiting: String?
    let error: String?
    let mining: Bool?
    let paused: Bool?
    let rules: FleetRules?
    let stats: HashStats?
}

func formatHashrate(_ h: Double) -> String {
    if h >= 1000 { return String(format: "%.2f kH/s", h / 1000) }
    return String(format: "%.0f H/s", h)
}

@MainActor
final class Worker: ObservableObject {
    @Published var status: WorkerStatus?
    @Published var reachable = false
    @Published var startAtLogin = SMAppService.mainApp.status == .enabled
    private var child: Process?
    private var timer: Timer?

    init() {
        Task { await self.launchIfNeeded() }
        timer = Timer.scheduledTimer(withTimeInterval: 3, repeats: true) { [weak self] _ in
            Task { @MainActor in await self?.refresh() }
        }
    }

    var binaryPath: String { Bundle.main.resourcePath! + "/averion-p2pool" }

    func launchIfNeeded() async {
        await refresh()
        if reachable { return } // already running (for example started from a terminal)
        let p = Process()
        p.executableURL = URL(fileURLWithPath: binaryPath)
        p.arguments = ["worker"]
        p.standardOutput = FileHandle.nullDevice
        p.standardError = FileHandle.nullDevice
        do { try p.run(); child = p } catch {
            let a = NSAlert()
            a.messageText = "Averion P2Pool couldn't start"
            a.informativeText = error.localizedDescription
            a.runModal()
        }
    }

    func refresh() async {
        do {
            let (data, _) = try await URLSession.shared.data(from: workerURL.appendingPathComponent("api/status"))
            status = try JSONDecoder().decode(WorkerStatus.self, from: data)
            reachable = true
        } catch {
            reachable = false
        }
    }

    func post(_ path: String) {
        var req = URLRequest(url: workerURL.appendingPathComponent(path))
        req.httpMethod = "POST"
        req.setValue("1", forHTTPHeaderField: "X-Averion")
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = "{}".data(using: .utf8)
        Task {
            _ = try? await URLSession.shared.data(for: req)
            await self.refresh()
        }
    }

    func openPage() { NSWorkspace.shared.open(workerURL) }

    func setStartAtLogin(_ on: Bool) {
        do {
            if on { try SMAppService.mainApp.register() } else { try SMAppService.mainApp.unregister() }
        } catch {
            let a = NSAlert()
            a.messageText = "Couldn't change Start at login"
            a.informativeText = error.localizedDescription
            a.runModal()
        }
        startAtLogin = SMAppService.mainApp.status == .enabled
    }

    func quit() {
        if let p = child, p.isRunning {
            p.interrupt() // the worker stops XMRig cleanly on Ctrl+C
            let deadline = Date().addingTimeInterval(8)
            while p.isRunning && Date() < deadline { usleep(100_000) }
            if p.isRunning { p.terminate() }
        }
        NSApp.terminate(nil)
    }

    var headline: String {
        guard reachable, let s = status else { return "Starting…" }
        if s.paired != true { return "Not paired: open the worker page" }
        if let e = s.error, !e.isEmpty { return "Needs attention: \(e)" }
        if s.paused == true { return "Paused on this Mac" }
        if s.mining == true { return "Mining · " + formatHashrate(s.stats?.hashrate ?? 0) }
        if s.host_ok != true { return s.waiting ?? "Can't reach the host" }
        if let w = s.waiting, !w.isEmpty { return "Waiting: " + w }
        return "Waiting for the host"
    }

    var rulesLine: String? {
        guard let r = status?.rules else { return nil }
        var parts: [String] = []
        if r.schedule_on == true { parts.append("mines \(r.start ?? "")–\(r.end ?? "")") }
        if r.pause_on_battery == true { parts.append("pauses on battery") }
        if r.idle_only == true { parts.append("only when idle \(r.idle_minutes ?? 0) min") }
        if let t = r.threads, t > 0 { parts.append("\(t) threads") }
        return parts.isEmpty ? nil : "Rules: " + parts.joined(separator: " · ")
    }

    var label: String {
        guard let s = status, s.mining == true else { return "" }
        return formatHashrate(s.stats?.hashrate ?? 0)
    }
}

@main
struct AverionWorkerApp: App {
    @StateObject private var worker = Worker()

    var body: some Scene {
        MenuBarExtra {
            Text(worker.headline)
            if let r = worker.rulesLine { Text(r) }
            if let h = worker.status?.host, worker.status?.paired == true { Text("Host: \(h)") }
            Divider()
            if worker.status?.paused == true {
                Button("Resume mining") { worker.post("api/resume") }
            } else {
                Button("Pause on this Mac") { worker.post("api/pause") }
            }
            Button("Open worker page…") { worker.openPage() }
            Toggle("Start at login", isOn: Binding(
                get: { worker.startAtLogin },
                set: { worker.setStartAtLogin($0) }))
            Divider()
            Text("Averion P2Pool \(worker.status?.version ?? "")")
            Button("Stop mining and quit") { worker.quit() }
                .keyboardShortcut("q")
        } label: {
            HStack(spacing: 4) {
                Image(systemName: worker.status?.mining == true ? "hammer.fill" : "hammer")
                if !worker.label.isEmpty { Text(worker.label) }
            }
        }
    }
}
