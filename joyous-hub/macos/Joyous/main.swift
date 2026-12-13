// Joyous menu-bar app: a small front end for the hub and its bridges, which
// run as launchd agents bundled in this app (Contents/Library/LaunchAgents)
// and registered with SMAppService. macOS attributes their Bluetooth and
// Local Network use to Joyous, so permission is asked once, for the app.
import AppKit
import ServiceManagement

struct Service {
    let key: String      // config file / log folder stem
    let title: String
    let plist: String    // in Contents/Library/LaunchAgents
    var agent: SMAppService { SMAppService.agent(plistName: plist) }
}

let hub = Service(key: "hub", title: "Joyous hub", plist: "com.zippysoft.joyous.hub.plist")
let bridges = [
    Service(key: "inkjoy", title: "InkJoy frames", plist: "com.zippysoft.joyous.inkjoy-bridge.plist"),
    Service(key: "samsung", title: "Samsung frames", plist: "com.zippysoft.joyous.samsung-bridge.plist"),
    Service(key: "nixplay", title: "Nixplay frames", plist: "com.zippysoft.joyous.nixplay-bridge.plist"),
    Service(key: "remarkable", title: "reMarkable tablets", plist: "com.zippysoft.joyous.remarkable-bridge.plist"),
]

let fm = FileManager.default
let home = fm.homeDirectoryForCurrentUser
let configDir = home.appendingPathComponent("Library/Application Support/Joyous")
let dataDir = configDir.appendingPathComponent("data")
let logRoot = home.appendingPathComponent("Library/Logs/Joyous")
let webURL = URL(string: "http://localhost:18080/")!

/// Default config files, written only when missing, with absolute paths
/// (the bundled agents can't expand ~). Everything else (ports, allow
/// lists, hub addresses) comes from the binaries' own defaults.
func defaultConfigs() -> [String: String] {
    func q(_ u: URL) -> String { "\"\(u.path)\"" }
    let host = (ProcessInfo.processInfo.hostName.components(separatedBy: ".").first ?? "localhost").lowercased()
    return [
        "config.yaml": """
        listen_mqtt: ":1883"
        listen_http: ":18080"
        data_dir: \(q(dataDir))
        server_addr: "\(host).local:18080"
        discover_subnets: ""
        log_dir: \(q(logRoot.appendingPathComponent("hub")))
        """,
        "inkjoy-config.yaml": """
        data_dir: \(q(configDir.appendingPathComponent("data-inkjoy")))
        hub_data_dir: \(q(dataDir))
        log_dir: \(q(logRoot.appendingPathComponent("inkjoy")))
        """,
        "samsung-config.yaml": """
        data_dir: \(q(configDir.appendingPathComponent("data-samsung")))
        hub_data_dir: \(q(dataDir))
        server_addr: "\(host).local:18080"
        log_dir: \(q(logRoot.appendingPathComponent("samsung")))
        """,
        "nixplay-config.yaml": """
        data_dir: \(q(configDir.appendingPathComponent("data-nixplay")))
        keychain_account: ""
        log_dir: \(q(logRoot.appendingPathComponent("nixplay")))
        """,
        "remarkable-config.yaml": """
        data_dir: \(q(configDir.appendingPathComponent("data-remarkable")))
        log_dir: \(q(logRoot.appendingPathComponent("remarkable")))
        """,
    ]
}

func writeDefaultConfigs() {
    try? fm.createDirectory(at: configDir, withIntermediateDirectories: true)
    try? fm.createDirectory(at: logRoot, withIntermediateDirectories: true)
    for (name, body) in defaultConfigs() {
        let url = configDir.appendingPathComponent(name)
        if fm.fileExists(atPath: url.path) { continue }
        try? (body + "\n").write(to: url, atomically: true, encoding: .utf8)
        try? fm.setAttributes([.posixPermissions: 0o600], ofItemAtPath: url.path)
    }
}

/// Services installed by scripts/install-local.sh (labels com.joyous.*; the
/// app's are com.zippysoft.joyous.*). Running both would fight over ports.
func legacyAgents() -> [String] {
    let dir = home.appendingPathComponent("Library/LaunchAgents")
    let names = (try? fm.contentsOfDirectory(atPath: dir.path)) ?? []
    return names.filter { $0.hasPrefix("com.joyous.") && $0.hasSuffix(".plist") }
}

final class AppDelegate: NSObject, NSApplicationDelegate, NSMenuDelegate {
    let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
    var hubUp = false
    var timer: Timer?

    func applicationDidFinishLaunching(_ note: Notification) {
        if let button = item.button {
            button.image = NSImage(systemSymbolName: "photo.on.rectangle", accessibilityDescription: "Joyous")
        }
        let menu = NSMenu()
        menu.delegate = self
        item.menu = menu

        writeDefaultConfigs()
        let firstRun = !UserDefaults.standard.bool(forKey: "registered")
        if firstRun && legacyAgents().isEmpty {
            try? hub.agent.register()
            try? SMAppService.mainApp.register()
            UserDefaults.standard.set(true, forKey: "registered")
            DispatchQueue.main.asyncAfter(deadline: .now() + 3) { NSWorkspace.shared.open(webURL) }
        }
        poll()
        timer = Timer.scheduledTimer(withTimeInterval: 5, repeats: true) { [weak self] _ in self?.poll() }
    }

    /// Is the hub answering HTTP?
    func poll() {
        var req = URLRequest(url: webURL)
        req.timeoutInterval = 2
        URLSession.shared.dataTask(with: req) { _, resp, _ in
            let up = (resp as? HTTPURLResponse) != nil
            DispatchQueue.main.async {
                self.hubUp = up
                self.item.button?.appearsDisabled = !up
            }
        }.resume()
    }

    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.removeAllItems()
        let status: String
        switch hub.agent.status {
        case .requiresApproval: status = "Hub needs approval in System Settings"
        case .notRegistered, .notFound: status = "Hub is off"
        default: status = hubUp ? "Hub is running" : "Hub is starting…"
        }
        let head = NSMenuItem(title: status, action: nil, keyEquivalent: "")
        head.isEnabled = false
        menu.addItem(head)

        let legacy = legacyAgents()
        if !legacy.isEmpty {
            let warn = NSMenuItem(title: "A script-installed Joyous is also set up (\(legacy.count) service\(legacy.count == 1 ? "" : "s")): remove it with uninstall-local.sh first", action: nil, keyEquivalent: "")
            warn.isEnabled = false
            menu.addItem(warn)
        }
        if hub.agent.status == .requiresApproval || bridges.contains(where: { $0.agent.status == .requiresApproval }) {
            menu.addItem(withTitle: "Approve in System Settings…", action: #selector(openLoginItems), keyEquivalent: "").target = self
        }
        menu.addItem(.separator())
        let open = menu.addItem(withTitle: "Open Joyous", action: #selector(openWeb), keyEquivalent: "o")
        open.target = self
        open.isEnabled = hubUp

        menu.addItem(.separator())
        menu.addItem(toggle(hub))
        for b in bridges { menu.addItem(toggle(b)) }

        menu.addItem(.separator())
        let login = menu.addItem(withTitle: "Show in menu bar at login", action: #selector(toggleLogin), keyEquivalent: "")
        login.target = self
        login.state = SMAppService.mainApp.status == .enabled ? .on : .off
        menu.addItem(withTitle: "Settings folder", action: #selector(openSettings), keyEquivalent: "").target = self
        menu.addItem(withTitle: "Logs", action: #selector(openLogs), keyEquivalent: "").target = self
        menu.addItem(.separator())
        let version = Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? "?"
        let v = NSMenuItem(title: "Joyous \(version)", action: nil, keyEquivalent: "")
        v.isEnabled = false
        menu.addItem(v)
        menu.addItem(withTitle: "Quit menu (services keep running)", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
    }

    func toggle(_ s: Service) -> NSMenuItem {
        let it = NSMenuItem(title: s.title, action: #selector(toggleService(_:)), keyEquivalent: "")
        it.target = self
        it.representedObject = s.plist
        switch s.agent.status {
        case .enabled: it.state = .on
        case .requiresApproval: it.state = .mixed
        default: it.state = .off
        }
        return it
    }

    @objc func toggleService(_ sender: NSMenuItem) {
        guard let plist = sender.representedObject as? String,
              let s = ([hub] + bridges).first(where: { $0.plist == plist }) else { return }
        do {
            if s.agent.status == .enabled {
                try s.agent.unregister()
            } else {
                if !legacyAgents().isEmpty {
                    alert("Joyous is also installed by script", "Run uninstall-local.sh from the old install first: both would use the same ports.")
                    return
                }
                try s.agent.register()
            }
        } catch {
            alert("Couldn't change \(s.title)", error.localizedDescription)
        }
        poll()
    }

    @objc func toggleLogin() {
        let app = SMAppService.mainApp
        do {
            if app.status == .enabled { try app.unregister() } else { try app.register() }
        } catch {
            alert("Couldn't change login item", error.localizedDescription)
        }
    }

    @objc func openWeb() { NSWorkspace.shared.open(webURL) }
    @objc func openSettings() { NSWorkspace.shared.open(configDir) }
    @objc func openLogs() {
        try? fm.createDirectory(at: logRoot, withIntermediateDirectories: true)
        NSWorkspace.shared.open(logRoot)
    }
    @objc func openLoginItems() { SMAppService.openSystemSettingsLoginItems() }

    func alert(_ title: String, _ text: String) {
        let a = NSAlert()
        a.messageText = title
        a.informativeText = text
        NSApp.activate(ignoringOtherApps: true)
        a.runModal()
    }
}

let app = NSApplication.shared
let delegate = AppDelegate()
app.delegate = delegate
app.setActivationPolicy(.accessory)
app.run()
