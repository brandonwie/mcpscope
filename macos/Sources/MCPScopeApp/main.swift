import AppKit

// The app is a menu bar app. It gets a Dock icon only while one of its windows is open.
MainActor.assumeIsolated {
    let app = NSApplication.shared, delegate = AppDelegate()
    app.setActivationPolicy(.accessory)
    app.delegate = delegate
    // The app does not keep its delegate alive.
    withExtendedLifetime(delegate) { app.run() }
}
