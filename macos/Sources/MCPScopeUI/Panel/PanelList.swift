import MCPScopeCore
import SwiftUI

/// What stands between the header and the footer.
struct PanelBody: View {
    @Environment(AppStore.self) private var store
    @Environment(PanelModel.self) private var panel

    var body: some View {
        switch panel.content {
        case .reading:
            Color.clear.frame(height: store.preferences.panelListHeight ?? 240)
        case .nothing:
            Color.clear.frame(height: 0)
        case .noRepository:
            FirstSteps()
        case .list:
            VStack(spacing: 0) {
                PanelDivider()
                list
            }
            .onGeometryChange(for: CGFloat.self, of: { $0.size.height }) { height in
                if !panel.isSearching { store.preferences.panelListHeight = height }
            }
        }
    }

    private var list: some View {
        ScrollViewReader { scroll in
            ScrollView {
                PanelList()
                    .padding(.vertical, 6)
                    // Even a list in which nothing works must be easy to read, so its names only get the colour of
                    // the second level.
                    .foregroundStyle(panel.isDimmed ? AnyShapeStyle(.detail) : AnyShapeStyle(.primary))
                    .background { FloatingScroller() }
            }
            .scrollBounceBehavior(.basedOnSize)
            .onChange(of: panel.current) { _, row in
                if let row { scroll.scrollTo(row) }
            }
        }
    }
}

/// The repositories with the servers of one of them, or what the search has found.
private struct PanelList: View {
    @Environment(PanelModel.self) private var panel
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            if panel.isSearching {
                let results = panel.results, current = panel.current
                ForEach(results) { result in
                    PanelServerRow(server: result.server, repo: result.repo, isHighlighted: result.id == current, isResult: true).id(result.id)
                }
                if results.isEmpty {
                    Text("No server or repository matches “\(panel.query)”")
                        .font(.system(size: 13))
                        .foregroundStyle(.detail)
                        .lineLimit(2)
                        .padding(.leading, Theme.panelText)
                        .padding(.trailing, Theme.panelEdge)
                        .frame(maxWidth: .infinity, minHeight: Theme.panelRow, alignment: .leading)
                }
            } else {
                let repos = panel.repos, open = panel.openRepo?.slug
                ForEach(repos) { repo in
                    // A line above and below the open repository shows where its servers end.
                    if repo.slug == open, repo.id != repos.first?.id { PanelDivider().padding(.vertical, 6) }
                    PanelRepo(repo: repo, isOpen: repo.slug == open)
                    if repo.slug == open, repo.id != repos.last?.id { PanelDivider().padding(.vertical, 6) }
                }
            }
        }
        .animation(reduceMotion ? nil : .easeInOut(duration: 0.2), value: panel.openRepo?.slug)
    }
}

/// Lets the scroll bar float over the list also when the user always wants to see scroll bars. A bar in a column
/// of its own would push the switches away from the edge where everything else in the panel ends. The bar shows
/// itself for a moment when the panel opens, because a list that ends below a whole row looks complete.
private struct FloatingScroller: NSViewRepresentable {
    func makeNSView(context: Context) -> NSView { Seeker() }
    func updateNSView(_ view: NSView, context: Context) {}

    private final class Seeker: NSView {
        init() {
            super.init(frame: .zero)
            NotificationCenter.default.addObserver(self, selector: #selector(styleChanged),
                                                   name: NSScroller.preferredScrollerStyleDidChangeNotification, object: nil)
        }

        @available(*, unavailable)
        required init?(coder: NSCoder) { fatalError("not used") }

        override func viewDidMoveToWindow() {
            super.viewDidMoveToWindow()
            enclosingScrollView?.scrollerStyle = .overlay
            // The list gets its height after this.
            if window != nil { DispatchQueue.main.async { [weak self] in self?.enclosingScrollView?.flashScrollers() } }
        }

        /// Somebody has connected a mouse. The scroll view takes the style of the system then, so this comes after it.
        @objc private func styleChanged() {
            DispatchQueue.main.async { [weak self] in self?.enclosingScrollView?.scrollerStyle = .overlay }
        }
    }
}

/// The two ways to begin.
private struct FirstSteps: View {
    @Environment(AppStore.self) private var store
    @Environment(PanelModel.self) private var panel

    var body: some View {
        HStack(spacing: Theme.gap) {
            // Without a service the header has the prominent button already.
            if panel.lines.first?.line.button == nil {
                Button("Connect Repository…") { store.chooseFolderFromPanel() }.buttonStyle(.borderedProminent)
            } else {
                Button("Connect Repository…") { store.chooseFolderFromPanel() }
            }
            Button("Import Servers…") { store.leavePanel(for: .connect) }
        }
        .padding(.leading, Theme.panelText)
        .padding(.top, 4)
        .padding(.bottom, 14)
    }
}
