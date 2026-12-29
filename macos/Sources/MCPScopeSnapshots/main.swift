import AppKit
import MCPScopeUI
import SwiftUI

// mcpscope-snapshots <folder>|--check [--inactive] [--contrast] [--size 900x560] [--controls] [--exact] [name...]
//
// Writes a picture of every scene, or of those whose names start with one of the given names, in dark and
// light mode. The windows are real, so that materials and controls look as they do on a Mac. They open
// behind all other windows. The terminal needs the permission to record the screen.
//
// --inactive draws the window as it looks behind another app, --contrast with Increase Contrast, and --size
// gives the main window another size. --controls also activates Global review
// buttons through the sample window’s accessibility tree in check mode.
// --check runs the scenes with invisible windows, checks the controls and
// writes no pictures. It needs a Mac desktop but no screen recording access.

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
    var exerciseControls = false
    var exact = false
    var isInactive = false
    var hasContrast = false
    var size = NSSize(width: 1180, height: 760)
    var names: [String] = []

    init(_ arguments: [String]) {
        var rest = arguments[...]
        while let word = rest.popFirst() {
            switch word {
            case "--controls": exerciseControls = true
            case "--exact": exact = true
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
    let panelSize = NSSize(width: Theme.panelWidth, height: Theme.panelMaxHeight)
    switch scene.surface {
    case let .search(text): (content, size, isPanel) = (AnyView(PanelRootView(store: store, query: text)), panelSize, true)
    case .panel: (content, size, isPanel) = (AnyView(PanelRootView(store: store)), panelSize, true)
    case .window: (content, size, isPanel) = (AnyView(MainWindowView(store: store)), options.size, false)
    case .settings: (content, size, isPanel) = (AnyView(SettingsView(store: store, loginItem: SampleLoginItem())), NSSize(width: 540, height: 0), false)
    case let .form(form): (content, size, isPanel) = (AnyView(form.environment(store).fixedSize()), .zero, false)
    }
    let style: NSWindow.StyleMask = isPanel ? [.borderless, .nonactivatingPanel]
        : [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView]
    let window = ActiveLookingPanel(contentRect: NSRect(origin: .zero, size: size), styleMask: style, backing: .buffered, defer: false)
    window.looksActive = !options.isInactive
    window.hidesOnDeactivate = false
    window.isReleasedWhenClosed = false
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
        window.setContentSize(size == .zero ? hosting.view.fittingSize : size.height > 0 ? size
                                  : hosting.sizeThatFits(in: NSSize(width: size.width, height: 2000)))
    }
    return window
}

/// The windows of a group are made before its first picture. That can take longer than a notice or the offer of Undo stays,
/// a service starts or the store waits for a sign-in. Here none of them ends.
private let endless: AppStore.Timing = {
    var timing = AppStore.Timing()
    let hour = Duration.seconds(3600)
    (timing.success, timing.info, timing.warning, timing.undo, timing.serviceStart, timing.signIn) = (hour, hour, hour, hour, hour, hour)
    return timing
}()

/// Returns the names of the pictures that the system refused.
@MainActor
private func render(to folder: String, _ options: Options) async -> [String] {
    let scenes = Scene.all.filter { scene in
        options.names.isEmpty || options.names.contains { options.exact ? scene.name == $0 : scene.name.hasPrefix($0) }
    }
    if options.exact {
        let unknown = Set(options.names).subtracting(scenes.map(\.name))
        if !unknown.isEmpty { return ["unknown scenes: " + unknown.sorted().joined(separator: ", ")] }
    }
    if folder == "--check" {
        guard !scenes.isEmpty else { return ["no scenes matched the given names"] }
        guard Set(scenes.map(\.name)).count == scenes.count else { return ["duplicate scene names"] }
    }
    // In groups: with the windows of all scenes open at once, this needs several gigabytes, and a small computer never ends.
    var missing: [String] = []
    for start in stride(from: 0, to: scenes.count, by: 12) {
        missing += await render(Array(scenes[start ..< min(start + 12, scenes.count)]), to: folder, options)
    }
    if folder == "--check", missing.isEmpty {
        print("Checked \(scenes.count) scenes in \(options.looks.count) appearances.")
    }
    return missing
}

@MainActor
private func render(_ scenes: [Scene], to folder: String, _ options: Options) async -> [String] {
    var ready: [(window: NSWindow, scene: Scene, name: String, store: AppStore)] = []
    var missing: [String] = []
    defer {
        for (window, _, _, store) in ready {
            if let sheet = window.attachedSheet { window.endSheet(sheet) }
            window.close()
            store.stop()
        }
    }
    for scene in scenes {
        for (mode, appearance) in options.looks {
            let backend = scene.sample(scene.mood)
            if let sample = backend as? Sample { scene.setUp(sample) }
            let store = AppStore(backend: backend, daemon: SampleDaemon(), preferences: AppPreferences(defaults: SampleDefaults()), timing: endless)
            if case let .window(route) = scene.surface { store.route = route }
            await store.refresh().value
            await store.loadActivity().value
            await scene.prepare(store)
            let window = window(for: scene, store: store, options)
            window.appearance = NSAppearance(named: appearance)
            if folder == "--check" {
                window.alphaValue = 0
                window.ignoresMouseEvents = true
            }
            if let screen = NSScreen.main?.frame {
                window.setFrameOrigin(NSPoint(x: screen.midX - window.frame.width / 2, y: screen.midY - window.frame.height / 2))
            }
            window.orderBack(nil)
            ready.append((window, scene, "\(scene.name)-\(mode)", store))
        }
    }
    // One wait for all windows: lists and materials need a moment to draw.
    try? await Task.sleep(for: .seconds(1.2))
    for (window, scene, name, store) in ready {
        do { try await scene.act(store, window) }
        catch {
            // When drawing pictures, keep the window for inspection even after a failed action.
            if folder == "--check" { missing.append("\(name): \(error)") }
            else { print("\(name): \(error)") }
        }
    }
    // With the cursor in a field for a key, the system shows a menu with the password managers of this Mac over the form.
    for (window, _, _, _) in ready where (window.firstResponder as? NSTextView)?.delegate is NSSecureTextField { window.makeFirstResponder(nil) }
    try? await Task.sleep(for: .seconds(0.5))
    if folder == "--check" {
        for (window, scene, name, store) in ready {
            if let reason = sceneProblem(window, scene: scene.name, store: store) {
                missing.append("\(name): \(reason)")
            } else if options.exerciseControls && (scene.name.hasPrefix("window-global") || scene.name.hasPrefix("form-global-")) {
                do { try await checkGlobalControls(in: window, scene: scene.name, store: store) }
                catch { missing.append("\(name): \(error)") }
            } else if scene.name == "window-servers-none-selected" || scene.name == "window-servers-one-repository" {
                do { try await checkServerActions(in: window, scene: scene.name, store: store) }
                catch { missing.append("\(name): \(error)") }
            }
        }
        return missing
    }
    func shoot(_ window: NSWindow, _ name: String) -> Process {
        let shot = Process()
        shot.executableURL = URL(fileURLWithPath: "/usr/sbin/screencapture")
        shot.arguments = ["-x", "-o", "-l\(window.windowNumber)", "\(folder)/\(name).png"]
        try? shot.run()
        return shot
    }
    // The system refuses some of the pictures when it has to take many at once.
    for start in stride(from: 0, to: ready.count, by: 4) {
        let shots = ready[start ..< min(start + 4, ready.count)].map { ($0.window, $0.name, shoot($0.window, $0.name)) }
        for (window, name, shot) in shots {
            shot.waitUntilExit()
            var last = shot
            for _ in 1 ... 5 where last.terminationStatus != 0 {
                try? await Task.sleep(for: .seconds(0.2))
                last = shoot(window, name)
                last.waitUntilExit()
            }
            if last.terminationStatus != 0 { missing.append(name) }
            print("\(name).png \(Int(window.frame.width))x\(Int(window.frame.height))")
        }
    }
    return missing
}

guard CommandLine.arguments.count > 1 else {
    print("usage: mcpscope-snapshots <folder>|--check [--inactive] [--contrast] [--size 900x560] [--controls] [--exact] [scene name...]")
    exit(2)
}
private let folder = CommandLine.arguments[1]
if folder != "--check" { try FileManager.default.createDirectory(atPath: folder, withIntermediateDirectories: true) }
if CommandLine.arguments.contains("--contrast") { increaseContrast() }
// A Mac with a mouse draws scroll bars all the time. The pictures are to be the same on every Mac.
UserDefaults.standard.setVolatileDomain(["AppleShowScrollBars": "WhenScrolling"], forName: UserDefaults.argumentDomain)
NSApplication.shared.setActivationPolicy(.accessory)
Task { @MainActor in
    let missing = await render(to: folder, Options(Array(CommandLine.arguments.dropFirst(2))))
    if folder == "--check" {
        for problem in missing { print("FAIL: \(problem)") }
    } else if !missing.isEmpty {
        print("the system refused \(missing.count) pictures: \(missing.joined(separator: ", "))")
    }
    exit(missing.isEmpty ? 0 : 1)
}
NSApplication.shared.run()
