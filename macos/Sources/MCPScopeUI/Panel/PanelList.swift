import MCPScopeCore
import SwiftUI

/// What stands between the header and the footer.
struct PanelBody: View {
    @Environment(AppStore.self) private var store
    @Environment(PanelModel.self) private var panel

    // The scroll view is always there, and only its content changes. The header above it glides to another height
    // at times. A scroll view that comes and goes with its content then stops between two pixels, and all its text
    // is soft from there on.
    var body: some View {
        VStack(spacing: 0) {
            if panel.content == .list { PanelDivider() }
            ScrollViewReader { scroll in
                ScrollView {
                    // A new list shows its scroll bar for a moment.
                    content.background { FloatingScroller().id(panel.content) }
                }
                .scrollBounceBehavior(.basedOnSize)
                .onChange(of: panel.current) { _, row in
                    if let row { scroll.scrollTo(row) }
                }
            }
        }
        .onGeometryChange(for: CGFloat.self, of: { $0.size.height }) { height in
            if panel.content == .list, !panel.isSearching { store.preferences.panelListHeight = height }
        }
    }

    @ViewBuilder private var content: some View {
        switch panel.content {
        case .reading:
            Color.clear.frame(height: store.preferences.panelListHeight ?? 240)
        case .nothing:
            Color.clear.frame(height: 0)
        case .noRepository:
            PanelFirstSteps()
        case .list:
            PanelList()
                .padding(.vertical, 6)
                // Even a list in which nothing works must be easy to read, so its names only get the colour of
                // the second level.
                .foregroundStyle(panel.isDimmed ? AnyShapeStyle(.detail) : AnyShapeStyle(.primary))
        }
    }
}

/// The repositories with the servers of one of them, or what the search has found.
private struct PanelList: View {
    @Environment(PanelModel.self) private var panel
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            if panel.isSearching {
                let results = panel.results, current = panel.current
                ForEach(results) { result in
                    PanelServerRow(server: result.server, repo: result.repo, isHighlighted: result.id == current, isResult: true).id(result.id)
                }
                if results.isEmpty { NoResult() }
            } else {
                let repos = panel.repos, open = panel.openRepo?.slug
                ForEach(repos) { repo in
                    let isOpen = repo.slug == open
                    PanelRepo(repo: repo, isOpen: isOpen)
                        .padding(.vertical, isOpen ? 3 : 0)
                }
            }
        }
        .animation(reduceMotion ? nil : .easeInOut(duration: 0.2), value: panel.openRepo?.slug)
    }
}

/// A search that finds no switch. The name can exist all the same, and then this says why it has none.
private struct NoResult: View {
    @Environment(PanelModel.self) private var panel

    var body: some View {
        VStack(alignment: .leading, spacing: 3) {
            Text("No switch matches “\(panel.query)”").lineLimit(2)
            if let miss = panel.miss { Text(miss.reason).fixedSize(horizontal: false, vertical: true) }
        }
        .font(.system(size: 13))
        .foregroundStyle(.detail)
        .padding(.leading, Theme.panelText)
        .padding(.trailing, Theme.panelEdge)
        .padding(.vertical, 6)
        .frame(maxWidth: .infinity, minHeight: Theme.panelRow, alignment: .leading)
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

/// Entry points when the user has not connected a project yet.
private struct PanelFirstSteps: View {
    @Environment(AppStore.self) private var store
    @Environment(PanelModel.self) private var panel

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            if !store.servers.isEmpty {
                Button {
                    store.leavePanel(for: .global())
                } label: {
                    Label("Global Servers", systemImage: "globe")
                        .frame(maxWidth: .infinity)
                }
                .buttonStyle(PanelStartButton(prominent: panel.lines.first?.line.button == nil && !store.isFirstStart))
            }
            connectButton.buttonStyle(PanelStartButton(prominent: panel.lines.first?.line.button == nil && store.isFirstStart))
            Button {
                store.leavePanel(for: .connect)
            } label: {
                Label("Import Servers…", systemImage: "square.and.arrow.down")
                    .frame(maxWidth: .infinity)
            }
            .buttonStyle(PanelStartButton(prominent: false))
        }
        .controlSize(.large)
        .padding(.horizontal, Theme.panelEdge)
        .padding(.top, 2)
        .padding(.bottom, 12)
    }

    private var connectButton: some View {
        Button {
            store.chooseFolderFromPanel()
        } label: {
            Label("Connect Repository…", systemImage: "folder.badge.plus")
                .frame(maxWidth: .infinity)
        }
    }
}

/// An opaque label surface keeps button text legible over the panel material.
private struct PanelStartButton: ButtonStyle {
    let prominent: Bool

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.body.weight(.semibold))
            .foregroundStyle(prominent ? Color.white : Color.primary)
            .frame(minHeight: 36)
            .background {
                RoundedRectangle(cornerRadius: Theme.controlRadius)
                    .fill(prominent ? AnyShapeStyle(Theme.brand) : AnyShapeStyle(.cardFill))
                    .strokeBorder(.cardBorder, lineWidth: 1)
            }
            .opacity(configuration.isPressed ? 0.8 : 1)
            .contentShape(Rectangle())
    }
}
