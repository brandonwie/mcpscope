import AppKit
import Observation

/// Where a table stands. SwiftUI does not tell that before macOS 15.
@MainActor
@Observable
final class TableScroll {
    private(set) var isAtTop = true
    @ObservationIgnored private weak var view: NSScrollView?
    @ObservationIgnored private var observer: (any NSObjectProtocol)?

    func follow(_ view: NSScrollView) {
        guard view !== self.view else { return }
        stop()
        self.view = view
        view.contentView.postsBoundsChangedNotifications = true
        observer = NotificationCenter.default.addObserver(forName: NSView.boundsDidChangeNotification, object: view.contentView, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated { self?.update() }
        }
        update()
    }

    func stop() {
        observer.map(NotificationCenter.default.removeObserver)
        (observer, view) = (nil, nil)
    }

    func toTop() {
        guard let view else { return }
        view.contentView.scroll(to: NSPoint(x: view.contentView.bounds.minX, y: -view.contentView.contentInsets.top))
        view.reflectScrolledClipView(view.contentView)
    }

    private func update() {
        guard let view else { return }
        let isAtTop = view.contentView.bounds.minY + view.contentView.contentInsets.top < 4
        if isAtTop != self.isAtTop { self.isAtTop = isAtTop }
    }
}
