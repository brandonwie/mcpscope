import MCPScopeCore
import SwiftUI

/// A server in one repository with its switch, in the list and in the results of a search.
struct PanelServerRow: View {
    @Environment(AppStore.self) private var store
    @Environment(PanelModel.self) private var panel
    let server: RepoServerRow
    let repo: RepoRow
    let isHighlighted: Bool
    /// A result also names its repository.
    var isResult = false

    var body: some View {
        // Agents in a read-only repository do not use MCPScope, so its state says nothing about them.
        let state = repo.hasSwitches ? store.state(of: server, in: repo) : nil
        VStack(alignment: .leading, spacing: 0) {
            line(state)
            if let note = server.partialScope(in: repo) {
                Text(note)
                    .font(.detail).foregroundStyle(.detail)
                    .fixedSize(horizontal: false, vertical: true)
                    .padding(.leading, Theme.gutter + Theme.gap)
                    .padding(.bottom, 6)
            }
            if let failure = store.failure(of: item) {
                FailureText(notice: failure, text: failure.detail ?? failure.text).padding(.bottom, 6)
            } else if let note = store.stillStartedNote(of: server.name, in: repo.slug) {
                Text(note)
                    .font(.detail)
                    .foregroundStyle(.detail)
                    .lineLimit(3)
                    .fixedSize(horizontal: false, vertical: true)
                    .padding(.leading, Theme.gutter + Theme.gap)
                    .padding(.bottom, 6)
            }
        }
        .padding(.horizontal, Theme.panelEdge)
        .modifier(RowLight(isHighlighted: isHighlighted))
        .contentShape(Rectangle())
        .simultaneousGesture(
            TapGesture().onEnded {
                if let globalBy {
                    store.leavePanel(for: .global(globalBy))
                }
            },
            including: globalBy == nil ? .none : .all
        )
        .contextMenu {
            if let globalBy {
                Button {
                    store.leavePanel(for: .global(globalBy))
                } label: {
                    Label("Manage in Global", systemImage: "globe")
                }
            }
            Button {
                store.leavePanel(for: .servers(server.name))
            } label: {
                Label("Show in MCPScope", systemImage: "macwindow")
            }
            if hasSwitch { CopyCommandButton(store.command(for: item)) }
        }
    }

    private var item: PendingItem { .serverInRepo(server: server.name, repo: repo.slug) }
    private var globalBy: String? { store.globalOwner(of: server, in: repo) }
    private var hasSwitch: Bool { store.hasSwitch(server, in: repo) }
    /// A server that is off steps back, but not in a search, because there it is what the user looks for.
    private func isQuiet(_ state: ServerState?) -> Bool { hasSwitch && !server.enabled && !isResult && state?.glyph == nil }

    private func line(_ state: ServerState?) -> some View {
        HStack(spacing: 0) {
            // The spinner of `ServerSwitch` would take room from the name, so here it stands in the gutter.
            ZStack {
                if let glyph = state?.glyph, !store.isPending(item) { GlyphView(glyph: glyph, size: 14) }
                LateProgress(isActive: store.isPending(item))
            }
            .frame(width: Theme.gutter)
            .padding(.trailing, Theme.gap)
            // The names are what people look for, so the word beside them gets shorter first, and then it goes. The
            // symbol, the button or the line about Undo says the same.
            ViewThatFits(in: .horizontal) {
                words(state?.word, quiet: isQuiet(state))
                words(state?.shortWord, quiet: isQuiet(state))
                words(nil, quiet: isQuiet(state)).help(sentence(state))
                words(isResult ? nil : state?.shortWord, quiet: isQuiet(state), cutsNames: true).help(sentence(state))
            }
            if let globalBy {
                GlobalLinkBadge(owner: globalBy, serverName: server.name, compact: true) {
                    store.leavePanel(for: .global(globalBy))
                }
                .padding(.leading, Theme.gap)
                .opacity(panel.isDimmed ? 0.6 : 1)
            } else {
                if store.canUseNow(server, in: repo) {
                    Button("Use Now", action: useNow)
                        .buttonStyle(.bordered)
                        .controlSize(.small)
                        .fixedSize()
                        .padding(.leading, 6)
                        .help("Also use \(server.name) in sessions that already run")
                }
                if hasSwitch {
                    toggle(sentence(state))
                        .controlSize(.regular)
                        .tint(Theme.brand)
                        .padding(.leading, Theme.gap)
                        .opacity(panel.isDimmed ? 0.6 : 1)
                }
            }
        }
        .frame(height: Theme.panelRow)
        .accessibilityElement(children: .ignore)
        .accessibilityRepresentation { spoken(state).accessibilityAddTraits(isHighlighted ? .isSelected : []) }
    }

    private func words(_ word: String?, quiet: Bool, cutsNames: Bool = false) -> some View {
        HStack(spacing: 0) {
            Text(server.name)
                .font(.panelBody)
                .fontWeight(quiet ? .regular : .medium)
                .foregroundStyle(quiet ? AnyShapeStyle(.detail) : AnyShapeStyle(.primary))
                .fixedSize(horizontal: !cutsNames, vertical: false)
            if isResult {
                Text(repo.slug)
                    .font(.detail)
                    .foregroundStyle(.detail)
                    .fixedSize(horizontal: !cutsNames, vertical: false)
                    .padding(.leading, Theme.gap)
            }
            Spacer(minLength: word == nil ? 0 : Theme.gap)
            if let word { Text(word).font(.detail).foregroundStyle(.detail).fixedSize() }
        }
        .lineLimit(1)
        .truncationMode(.middle)
    }

    private func toggle(_ title: String) -> some View {
        Toggle(title, isOn: Binding(get: { server.enabled }, set: { store.setServer(server.name, in: repo.slug, on: $0) }))
            .toggleStyle(.switch)
            .labelsHidden()
    }

    /// The row for VoiceOver, with its actions.
    @ViewBuilder
    private func spoken(_ state: ServerState?) -> some View {
        if let globalBy {
            let label = globalBy == server.name ? "\(sentence(state)), Global" : "\(sentence(state)), Global via \(globalBy)"
            Button([label, server.partialScope(in: repo)].compactMap { $0 }.joined(separator: ", ")) {
                store.leavePanel(for: .global(globalBy))
            }
        } else if hasSwitch {
            toggle(sentence(state)).accessibilityActions {
                if store.canUseNow(server, in: repo) { Button("Use Now", action: useNow) }
            }
        } else {
            Text(sentence(state))
        }
    }

    /// Everything that the row says, except whether the switch is on.
    private func sentence(_ state: ServerState?) -> String {
        [isResult ? "\(server.name) in \(repo.slug)" : server.name, state?.word].compactMap { $0 }.joined(separator: ", ")
    }

    private func useNow() {
        store.setServer(server.name, in: repo.slug, on: true, exposure: .gateway)
    }
}
