import AppKit
import MCPScopeUI
import SwiftUI

// mcpscope-snapshots <folder> [--inactive] [--contrast] [--size 900x560] [name...]
//
// Writes a picture of every scene, or of those whose names start with one of the given names, in dark and
// light mode. The windows are real, so that materials and controls look as they do on a Mac. They open
// behind all other windows. The terminal needs the permission to record the screen.
//
// --inactive draws the window as it looks behind another app, --contrast with Increase Contrast, and --size
// gives the main window another size.

/// Draws like the window that has the keyboard, although it never gets it.
private final class ActiveLookingPanel: NSPanel {
    var looksActive = true
    override var isKeyWindow: Bool { looksActive }
    override var isMainWindow: Bool { looksActive }
    // Switches, selections and titles ask these methods of AppKit, which are in no header.
    @objc(hasKeyAppearance) private func hasKeyLook() -> Bool { looksActive }
    @objc(_hasKeyAppearance) private func hasOwnKeyLook() -> Bool { looksActive }
    @objc(hasMainAppearance) private func hasMainLook() -> Bool { looksActive }
    @objc(_hasMainAppearance) private func hasOwnMainLook() -> Bool { looksActive }
}

private struct Options {
    var isInactive = false
    var hasContrast = false
    var size = NSSize(width: 1180, height: 760)
    var names: [String] = []

    init(_ arguments: [String]) {
        var rest = arguments[...]
        while let word = rest.popFirst() {
            switch word {
            case "--inactive": isInactive = true
            case "--contrast": hasContrast = true
            case "--size":
                let numbers = (rest.popFirst() ?? "").split(separator: "x").compactMap { Double($0) }
                if numbers.count == 2 { size = NSSize(width: numbers[0], height: numbers[1]) }
            default: names.append(word)
            }
        }
    }

    var looks: [(name: String, appearance: NSAppearance.Name)] {
        hasContrast ? [("dark", .accessibilityHighContrastDarkAqua), ("light", .accessibilityHighContrastAqua)]
            : [("dark", .darkAqua), ("light", .aqua)]
    }
}

@MainActor
private func window(for scene: Scene, store: AppStore, _ options: Options) -> NSWindow {
    let content: AnyView, size: NSSize, isPanel: Bool
    switch scene.surface {
    case .panel: (content, size, isPanel) = (AnyView(PanelRootView(store: store)), NSSize(width: 360, height: 640), true)
    case .window: (content, size, isPanel) = (AnyView(MainWindowView(store: store)), options.size, false)
    case .settings: (content, size, isPanel) = (AnyView(SettingsView(store: store, loginItem: SampleLoginItem())), NSSize(width: 540, height: 0), false)
    }
    let style: NSWindow.StyleMask = isPanel ? [.borderless, .nonactivatingPanel]
        : [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView]
    let window = ActiveLookingPanel(contentRect: NSRect(origin: .zero, size: size), styleMask: style, backing: .buffered, defer: false)
    window.looksActive = !options.isInactive
    window.hidesOnDeactivate = false
    window.isFloatingPanel = false
    window.title = "MCPScope"
    if case .settings = scene.surface { window.title = "MCPScope Settings" }
    let hosting = NSHostingController(rootView: content.environment(\.controlActiveState, options.isInactive ? .inactive : .key))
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
        // As in the app: a page does not change the size of the window, but the settings window is as high as its content.
        if case .window = scene.surface { hosting.sizingOptions = [] }
        window.contentViewController = hosting
        window.setContentSize(size.height > 0 ? size : hosting.sizeThatFits(in: NSSize(width: size.width, height: 2000)))
    }
    return window
}

@MainActor
private func render(to folder: String, _ options: Options) async {
    let scenes = Scene.all.filter { scene in options.names.isEmpty || options.names.contains { scene.name.hasPrefix($0) } }
    var ready: [(NSWindow, String, AppStore)] = []
    for scene in scenes {
        for (mode, appearance) in options.looks {
            let sample = Sample(scene.mood)
            scene.setUp(sample)
            let store = AppStore(backend: sample, daemon: SampleDaemon(),
                                 preferences: AppPreferences(defaults: UserDefaults(suiteName: "mcpscope-snapshots")!))
            if case let .window(route) = scene.surface { store.route = route }
            await store.refresh().value
            await store.loadActivity().value
            await scene.prepare(store)
            let window = window(for: scene, store: store, options)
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
    print("usage: mcpscope-snapshots <folder> [--inactive] [--contrast] [--size 900x560] [scene name...]")
    exit(2)
}
private let folder = CommandLine.arguments[1]
try FileManager.default.createDirectory(atPath: folder, withIntermediateDirectories: true)
NSApplication.shared.setActivationPolicy(.accessory)
Task { @MainActor in
    await render(to: folder, Options(Array(CommandLine.arguments.dropFirst(2))))
    exit(0)
}
NSApplication.shared.run()
