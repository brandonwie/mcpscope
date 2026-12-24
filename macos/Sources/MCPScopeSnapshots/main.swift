import AppKit
import MCPScopeUI
import SwiftUI

// mcpscope-snapshots <folder> [name...]
//
// Writes a picture of every scene, or of those whose names start with one of the given names, in dark and
// light mode. The windows are real, so that materials and controls look as they do on a Mac. They open
// behind all other windows. The terminal needs the permission to record the screen.

/// Draws like the window that has the keyboard, although it never gets it.
private final class ActiveLookingPanel: NSPanel {
    override var isKeyWindow: Bool { true }
    override var isMainWindow: Bool { true }
}

@MainActor
private func window(for scene: Scene, store: AppStore) -> NSWindow {
    let content: AnyView, size: NSSize, isPanel: Bool
    switch scene.surface {
    case .panel: (content, size, isPanel) = (AnyView(PanelRootView(store: store)), NSSize(width: 360, height: 640), true)
    case .window: (content, size, isPanel) = (AnyView(MainWindowView(store: store)), NSSize(width: 1180, height: 760), false)
    case .settings: (content, size, isPanel) = (AnyView(SettingsView(store: store)), NSSize(width: 540, height: 620), false)
    }
    let style: NSWindow.StyleMask = isPanel ? [.borderless, .nonactivatingPanel]
        : [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView]
    let window = ActiveLookingPanel(contentRect: NSRect(origin: .zero, size: size), styleMask: style, backing: .buffered, defer: false)
    window.hidesOnDeactivate = false
    window.isFloatingPanel = false
    window.title = "MCPScope"
    let hosting = NSHostingController(rootView: content.environment(\.controlActiveState, .key))
    if isPanel {
        // The app draws the panel on the material of a menu.
        let material = NSVisualEffectView()
        (material.material, material.state, material.blendingMode) = (.popover, .active, .behindWindow)
        material.wantsLayer = true
        material.layer?.cornerRadius = 12
        material.layer?.masksToBounds = true
        (window.isOpaque, window.backgroundColor) = (false, .clear)
        hosting.view.translatesAutoresizingMaskIntoConstraints = false
        material.addSubview(hosting.view)
        NSLayoutConstraint.activate([
            hosting.view.leadingAnchor.constraint(equalTo: material.leadingAnchor), hosting.view.topAnchor.constraint(equalTo: material.topAnchor),
            hosting.view.trailingAnchor.constraint(equalTo: material.trailingAnchor), hosting.view.bottomAnchor.constraint(equalTo: material.bottomAnchor),
        ])
        window.contentView = material
        let height = hosting.sizeThatFits(in: NSSize(width: size.width, height: size.height)).height
        window.setContentSize(NSSize(width: size.width, height: min(max(height, 60), size.height)))
    } else {
        hosting.sceneBridgingOptions = [.toolbars, .title]
        window.toolbarStyle = .unified
        window.contentViewController = hosting
        window.setContentSize(size)
    }
    return window
}

@MainActor
private func render(to folder: String, names: [String]) async {
    let scenes = Scene.all.filter { scene in names.isEmpty || names.contains { scene.name.hasPrefix($0) } }
    var ready: [(NSWindow, String, AppStore)] = []
    for scene in scenes {
        for (mode, appearance) in [("dark", NSAppearance.Name.darkAqua), ("light", .aqua)] {
            let store = AppStore(backend: Sample(scene.mood), preferences: AppPreferences(defaults: UserDefaults(suiteName: "mcpscope-snapshots")!))
            if case let .window(route) = scene.surface { store.route = route }
            await store.refresh().value
            await store.loadActivity().value
            await scene.prepare(store)
            let window = window(for: scene, store: store)
            window.appearance = NSAppearance(named: appearance)
            if let screen = NSScreen.main?.frame {
                window.setFrameOrigin(NSPoint(x: screen.midX - window.frame.width / 2, y: screen.midY - window.frame.height / 2))
            }
            window.orderBack(nil)
            ready.append((window, "\(scene.name)-\(mode)", store))
        }
    }
    // One wait for all windows: lists and materials need a moment to draw.
    try? await Task.sleep(for: .seconds(1.2))
    let shots = ready.map { window, name, _ -> Process in
        let shot = Process()
        shot.executableURL = URL(fileURLWithPath: "/usr/sbin/screencapture")
        shot.arguments = ["-x", "-o", "-l\(window.windowNumber)", "\(folder)/\(name).png"]
        try? shot.run()
        print("\(name).png \(Int(window.frame.width))x\(Int(window.frame.height))")
        return shot
    }
    shots.forEach { $0.waitUntilExit() }
}

guard CommandLine.arguments.count > 1 else {
    print("usage: mcpscope-snapshots <folder> [scene name...]")
    exit(2)
}
private let folder = CommandLine.arguments[1]
try FileManager.default.createDirectory(atPath: folder, withIntermediateDirectories: true)
NSApplication.shared.setActivationPolicy(.accessory)
Task { @MainActor in
    await render(to: folder, names: Array(CommandLine.arguments.dropFirst(2)))
    exit(0)
}
NSApplication.shared.run()
