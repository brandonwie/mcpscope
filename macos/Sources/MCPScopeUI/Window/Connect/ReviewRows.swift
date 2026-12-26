import MCPScopeCore
import SwiftUI

/// Everything that the user should know and can choose before MCPScope connects a repository.
struct ReviewRows: View {
    @Environment(AppStore.self) private var store
    let repo: FoundRepo
    /// Why this is not the folder that the user chose.
    let choiceNote: String?
    /// In a list the row above says the name and the state already.
    let isListed: Bool
    /// A connected repository needs no review, but the user can ask for it, for example to add an agent.
    @State private var opensReview = false

    var body: some View {
        let review = ConnectReview(repo, connected: store.repos), isOpen = opensReview || review.isOpen
        Group {
            if let choiceNote { Text(choiceNote).fixedSize(horizontal: false, vertical: true) }
            state(review, isOpen: isOpen)
            if let codex = store.rowAboutCodex(in: repo) { row(codex) }
            if isOpen, repo.audit != nil, repo.isInGit {
                if !repo.options.readOnly, isOffered(review) { servers(review) }
                // Connect goes on with the choices from the moment of the click.
                if !repo.options.readOnly { agents(review).disabled(store.isPending(item)) }
                options(review).disabled(store.isPending(item))
            }
            if !review.notes.isEmpty { notes(review.notes) }
            if isOpen, isOffered(review) { buttons(review) }
        }
        .padding(.leading, isListed ? 14 + Theme.gap : 0)
    }

    /// While only a choice is missing, everything else about the connection stays in its place.
    private func isOffered(_ review: ConnectReview) -> Bool { review.canConnect || review.missingChoice != nil }

    // MARK: What it is

    private func state(_ review: ConnectReview, isOpen: Bool) -> some View {
        let text = Text(review.text).detailText().textSelection(.enabled)
        return VStack(alignment: .leading, spacing: 2) {
            HStack(alignment: .firstTextBaseline, spacing: Theme.gap) {
                if isListed {
                    text
                } else {
                    HStack(alignment: .firstTextBaseline, spacing: Theme.gap) {
                        if let glyph = review.glyph { GlyphView(glyph: glyph, size: 15).frame(width: glyphWidth) }
                        Text(review.title).fontWeight(.semibold)
                    }
                    // VoiceOver reads the text with the title, and not after the buttons.
                    .accessibilityElement(children: .combine).accessibilityValue(review.text)
                }
                Spacer(minLength: Theme.gap)
                if review.isBlocked || !isOpen { LateProgress(isActive: isBusy) }
                if review.isBlocked {
                    if let title = review.leaveOutButton {
                        Button(title) { change { for agent in review.agentsInTheWay { $0.setAgent(agent, on: false) } } }
                    }
                    if let folder = repo.folderToUse {
                        Button("Choose \((folder as NSString).lastPathComponent)") { store.scan(folder: URL(fileURLWithPath: folder)) }
                    }
                    Button("Check Again") { store.checkAgain(repo) }
                } else if !isOpen, let title = review.reviewButton {
                    Button(title) { openReview() }.disabled(store.isPending(item))
                }
                if !isOpen || !isOffered(review) { openButton(review).buttonStyle(.borderedProminent) }
            }
            if !isListed { text.padding(.leading, review.glyph == nil ? 0 : glyphWidth + Theme.gap).accessibilityHidden(true) }
        }
    }

    /// Something about the connected repository, in the words of its page and with the same button.
    private func row(_ item: AttentionItem) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: Theme.gap) {
            HStack(alignment: .firstTextBaseline, spacing: Theme.gap) {
                GlyphView(glyph: .note, size: 15).frame(width: glyphWidth)
                VStack(alignment: .leading, spacing: 3) {
                    Text(item.title)
                    Text(item.detail).font(.detail).foregroundStyle(.detail)
                }
                .fixedSize(horizontal: false, vertical: true)
            }
            .accessibilityElement(children: .combine)
            Spacer(minLength: Theme.gap)
            LateProgress(isActive: store.isFixing(item))
            Button(item.buttonTitle) { store.fix(item) }.disabled(store.isFixing(item))
        }
    }

    private var glyphWidth: CGFloat { 18 }

    private func openReview() {
        opensReview = true
        change { $0.readOnly = false }
    }

    @ViewBuilder
    private func openButton(_ review: ConnectReview) -> some View {
        if let title = review.openButton, let slug = review.row?.slug { Button(title) { store.show(.repos(slug)) } }
    }

    // MARK: Servers

    @ViewBuilder
    private func servers(_ review: ConnectReview) -> some View {
        if !review.handled.isEmpty {
            ReviewRow("MCPScope will handle") { Text(review.handled.joined(separator: ", ")) }.accessibilityElement(children: .combine)
        }
        if !review.kept.isEmpty {
            ReviewRow("Stays as it is") {
                VStack(alignment: .leading, spacing: 5) {
                    ForEach(review.kept) { server in
                        HStack(alignment: .firstTextBaseline, spacing: Theme.gap) {
                            Text(server.name)
                            Text(server.reason).font(.detail).foregroundStyle(.detail)
                        }
                        .accessibilityElement(children: .combine)
                    }
                }
            }
        }
        if let worktrees = review.worktrees {
            ReviewRow("Worktrees") { Text(worktrees) }.accessibilityElement(children: .combine)
        }
    }

    // MARK: Agents

    private func agents(_ review: ConnectReview) -> some View {
        ReviewRow("Agents") {
            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 18) {
                    ForEach(review.agents) { agent in
                        Toggle(agent.name, isOn: option(agent.isOn) { $0.setAgent(agent.id, on: $1) })
                            .toggleStyle(.checkbox)
                            .disabled(!agent.canChange)
                    }
                }
                ForEach(review.leftOut, id: \.self) { Text($0).font(.detail).foregroundStyle(.detail) }
            }
        }
    }

    // MARK: Options

    @ViewBuilder
    private func options(_ review: ConnectReview) -> some View {
        if !repo.options.readOnly {
            if let reason = review.ownClaudeSettings {
                OptionRow("Leave .mcp.json alone and use my own Claude Code settings", reason,
                          isOn: option(repo.options.usesOwnClaudeSettings) { $0.usesOwnClaudeSettings = $1 })
            }
            if let removal = review.removal {
                OptionRow(removal, review.removalEffect,
                          isOn: option(repo.options.removesGlobalEntries) { $0.removesGlobalEntries = $1 })
            }
        }
        OptionRow("Read only", "MCPScope shows the servers here and changes no file.",
                  isOn: option(repo.options.readOnly) { $0.readOnly = $1 })
    }

    private func option(_ isOn: Bool, set: @escaping (inout ConnectOptions, Bool) -> Void) -> Binding<Bool> {
        Binding { isOn } set: { isOn in change { set(&$0, isOn) } }
    }

    private func change(_ edit: (inout ConnectOptions) -> Void) {
        var options = repo.options
        edit(&options)
        store.setOptions(options, of: repo)
    }

    // MARK: Notes and buttons

    private func notes(_ notes: [String]) -> some View {
        ReviewRow("Good to know") {
            VStack(alignment: .leading, spacing: 5) {
                ForEach(notes, id: \.self) { Text($0) }
            }
        }
    }

    private func buttons(_ review: ConnectReview) -> some View {
        HStack(spacing: Theme.gap) {
            if let missing = review.missingChoice {
                GlyphView(glyph: .problem, size: 14)
                Text(missing).fixedSize(horizontal: false, vertical: true)
            } else {
                Text(review.effect(dataFolder: dataFolder))
                    .font(.detail).foregroundStyle(.detail)
                    .fixedSize(horizontal: false, vertical: true)
            }
            Spacer(minLength: 16)
            if !review.isBlocked { LateProgress(isActive: isBusy) }
            openButton(review).prominent(!review.isWorthwhile)
            if let title = review.button {
                Button(title) { connect() }.prominent(review.isWorthwhile).disabled(isBusy)
            }
        }
        .padding(.vertical, 2)
    }

    /// The review stays open until the repository is connected as the user wants it.
    private func connect() {
        opensReview = false
        store.connect(repo)
    }

    private var item: PendingItem { .repo(repo.root) }
    private var isBusy: Bool { store.isPending(item) || repo.isBeingChecked }
    private var dataFolder: String { ((store.snapshot?.homeDir ?? "~/.mcpscope") as NSString).abbreviatingWithTildeInPath }
}

/// A fact about the repository: its name at the left, and what it is beside it.
private struct ReviewRow<Content: View>: View {
    let label: String
    let content: Content

    init(_ label: String, @ViewBuilder content: () -> Content) {
        self.label = label
        self.content = content()
    }

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: Theme.gap) {
            Text(label).frame(width: 150, alignment: .leading)
            content.frame(maxWidth: .infinity, alignment: .leading).fixedSize(horizontal: false, vertical: true)
        }
    }
}

extension View {
    @ViewBuilder
    func prominent(_ isProminent: Bool) -> some View {
        if isProminent { buttonStyle(.borderedProminent) } else { buttonStyle(.bordered) }
    }
}
