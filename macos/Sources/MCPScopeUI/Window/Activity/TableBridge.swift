import AppKit
import Observation
import SwiftUI

/// Reaches the AppKit table behind a SwiftUI table. Put it into the background of the table.
///
/// SwiftUI lays a new table out at another size first, and AppKit spreads the difference evenly over the columns. Then
/// names get too little room, or the last columns end under the inspector. So this view gives each column its width when
/// the table has found its place, and it keeps all columns in sight when the place becomes smaller. It also brings the
/// selected row into sight, because a link or another page can select it.
struct TableBridge: NSViewRepresentable {
    /// The width of each column in the normal window, from left to right. Nil stands for the width of its heading.
    let widths: [CGFloat?]
    /// The room between two columns, when it is not the normal one.
    var spacing: CGFloat?
    var selection: String?
    /// Learns where the table stands.
    var scroll: TableScroll?

    func makeNSView(context: Context) -> Finder { Finder() }

    func updateNSView(_ view: Finder, context: Context) {
        (view.scroll, view.spacing) = (scroll, spacing)
        guard view.widths != widths || view.selection != selection else { return }
        (view.widths, view.selection) = (widths, selection)
        view.needsLayout = true
    }

    static func dismantleNSView(_ view: Finder, coordinator: ()) { view.scroll?.stop() }

    final class Finder: NSView {
        var widths: [CGFloat?] = []
        var spacing: CGFloat?
        var selection: String?
        var scroll: TableScroll?
        private weak var table: NSTableView?
        private var settled: [CGFloat?] = []
        private var shown: String?

        override func viewDidMoveToWindow() {
            super.viewDidMoveToWindow()
            needsLayout = true
        }

        override func layout() {
            super.layout()
            // The table gets its size in the same pass, perhaps after this view.
            DispatchQueue.main.async { [weak self] in self?.settle() }
        }

        private func settle() {
            if table?.window == nil { (table, settled, shown) = (find(), [], nil) }
            guard let table, let view = table.enclosingScrollView else { return }
            scroll?.follow(view)
            let clip = view.contentView
            if settled != widths, table.tableColumns.count == widths.count {
                settled = widths
                if let spacing { table.intercellSpacing.width = spacing }
                for (column, width) in zip(table.tableColumns, widths) {
                    column.headerCell.lineBreakMode = .byTruncatingMiddle
                    column.headerToolTip = column.title
                    column.width = width ?? min(column.headerCell.cellSize.width + 4, 92)
                }
                table.sizeToFit()
            } else if table.frame.width > clip.bounds.width - clip.contentInsets.left - clip.contentInsets.right + 1 {
                table.sizeToFit()
            }
            if shown != selection, table.selectedRow >= 0 {
                shown = selection
                table.scrollRowToVisible(table.selectedRow)
            }
        }

        /// SwiftUI puts the table and its background side by side, a few levels up.
        private func find() -> NSTableView? {
            guard window != nil, !bounds.isEmpty else { return nil }
            let center = convert(NSPoint(x: bounds.midX, y: bounds.midY), to: nil)
            var parent = superview
            while let view = parent {
                if let table = view.tables().first(where: { $0.convert($0.visibleRect, to: nil).contains(center) }) { return table }
                parent = view.superview
            }
            return nil
        }
    }
}

private extension NSView {
    func tables() -> [NSTableView] {
        subviews.flatMap { view in (view as? NSTableView).map { [$0] } ?? view.tables() }
    }
}

/// Where a table stands. SwiftUI does not tell that before macOS 15.
@MainActor
@Observable
final class TableScroll {
    private(set) var isAtTop = true
    @ObservationIgnored private weak var view: NSScrollView?
    @ObservationIgnored private var observer: (any NSObjectProtocol)?

    fileprivate func follow(_ view: NSScrollView) {
        guard view !== self.view else { return }
        stop()
        self.view = view
        view.contentView.postsBoundsChangedNotifications = true
        observer = NotificationCenter.default.addObserver(forName: NSView.boundsDidChangeNotification, object: view.contentView, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated { self?.update() }
        }
        update()
    }

    fileprivate func stop() {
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
