import MCPScopeCore
import SwiftUI

/// What triggered the Global review sheet.
struct GlobalReviewRequest: Identifiable, Equatable {
    enum Mode: Equatable {
        case enable
        case editAgents
        case disable

        var targetEnabled: Bool { self != .disable }
    }

    let server: CatalogServerRow
    let mode: Mode
    var id: String { "\(server.name):\(mode)" }
}

/// Modal preview and confirmation sheet for turning a server on/off globally or changing its global agents.
/// Runs read-only `--dry-run` previews, tracks generation tokens to apply only the latest preview hash,
/// blocks apply on any blocker, and requires explicit opt-in consent for `--replace` only on eligible personal entries.
package struct GlobalReviewSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast

    let request: GlobalReviewRequest

    @State private var selectedAgents: Set<String> = []
    @State private var replaceApproved = false
    @State private var approvedEntries: [GlobalBlocker] = []
    @State private var approvedReview: String?
    @State private var isLoadingPreview = false
    @State private var isApplying = false
    @State private var previewGeneration = 0
    @State private var preview: GlobalServerResult?
    @State private var previewKey: PreviewKey?
    @State private var previewError: String?
    @State private var staleNotice: String?
    @State private var applyError: String?
    @State private var previewTask: Task<Void, Never>?

    private struct PreviewKey: Equatable {
        let server: String
        let enabled: Bool
        let agents: [String]
        let replace: Bool
    }

    private var targetEnabled: Bool { request.mode.targetEnabled }
    private var allowedAgents: [String] { store.allowedGlobalAgents(for: request.server) }
    private var orderedSelectedAgents: [String] { allowedAgents.filter(selectedAgents.contains) }

    private var currentKey: PreviewKey {
        PreviewKey(
            server: request.server.name,
            enabled: targetEnabled,
            agents: targetEnabled ? orderedSelectedAgents : [],
            replace: targetEnabled && replaceApproved
        )
    }

    /// True only when a non-blocked preview exists for the exact current selection and latest generation.
    private var canApply: Bool {
        guard !isLoadingPreview, !isApplying, previewError == nil else { return false }
        guard let preview, previewKey == currentKey else { return false }
        guard !preview.isBlocked, !preview.planSHA256.isEmpty else { return false }
        if targetEnabled, orderedSelectedAgents.isEmpty { return false }
        if request.mode == .editAgents && preview.files.allSatisfy(\.isUnchanged) { return false }
        return true
    }

    package var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            header
            Divider()
            ScrollViewReader { scroll in
                ScrollView {
                    VStack(alignment: .leading, spacing: 18) {
                        if let staleNotice {
                            bannerCard(
                                glyph: .problem,
                                title: "Preview Refreshed",
                                detail: staleNotice
                            )
                        }

                        if let applyError {
                            bannerCard(
                                glyph: .critical,
                                title: "Could Not Apply Change",
                                detail: applyError
                            )
                        }

                        if targetEnabled {
                            agentSelectionSection
                        }

                        previewBody
                    }
                    .padding(20)
                    .id("global.review.start")
                }
                .onChange(of: feedback) { _, message in
                    guard let message else { return }
                    // Confirm is pinned to the footer, so the user may be looking at the last file.
                    scroll.scrollTo("global.review.start", anchor: .top)
                    announce(message)
                }
            }
            Divider()
            footer
        }
        .frame(width: 600, height: targetEnabled ? 540 : 460)
        .interactiveDismissDisabled(isApplying)
        .tint(Theme.brand)
        .background(.appCanvas)
        .onAppear {
            if targetEnabled {
                selectedAgents = Set(store.initialGlobalAgents(for: request.server))
            }
            loadPreview()
        }
        .onDisappear {
            previewTask?.cancel()
            previewTask = nil
        }
    }

    private var feedback: String? { applyError ?? staleNotice ?? previewError }

    // MARK: - Header

    private var header: some View {
        HStack(alignment: .top, spacing: 14) {
            ZStack {
                let shape = RoundedRectangle(cornerRadius: 12, style: .continuous)
                shape.fill(targetEnabled ? AnyShapeStyle(.brandWash) : AnyShapeStyle(StateGlyph.problem.surface(colorScheme: colorScheme, contrast: contrast)))
                shape.strokeBorder(
                    targetEnabled
                        ? (contrast == .increased ? Theme.brand : Theme.brand.opacity(0.32))
                        : StateGlyph.problem.border(colorScheme: colorScheme, contrast: contrast),
                    lineWidth: contrast == .increased ? 1.5 : 1
                )
                Image(systemName: "globe")
                    .font(.system(size: 20, weight: .semibold))
                    .foregroundStyle(targetEnabled ? AnyShapeStyle(.brandInk) : AnyShapeStyle(StateGlyph.problem.color))
            }
            .frame(width: 42, height: 42)
            .accessibilityHidden(true)

            VStack(alignment: .leading, spacing: 4) {
                Text(sheetTitle)
                    .font(.pageHeadline)
                    .accessibilityAddTraits(.isHeader)
                if let identity = serverIdentity {
                    Text(identity).font(.body.weight(.medium)).foregroundStyle(.brandInk)
                        .lineLimit(2).truncationMode(.middle).textSelection(.enabled).help(identity)
                }
                Text(sheetSubtitle)
                    .font(.system(size: 13))
                    .foregroundStyle(.detail)
                    .fixedSize(horizontal: false, vertical: true)
            }
            Spacer(minLength: 0)
        }
        .padding(20)
        .background(.cardFill)
    }

    private var sheetTitle: String {
        switch request.mode {
        case .enable: return "Use \(request.server.name) in every folder?"
        case .editAgents: return "Choose agents for \(request.server.name)"
        case .disable: return "Restore projects for \(request.server.name)?"
        }
    }

    private var serverIdentity: String? {
        let server = request.server
        let destination = server.isRemote ? server.url.flatMap { URL(string: $0)?.host } : server.command
        let parts = [destination, server.account].compactMap { $0 }.filter { !$0.isEmpty }
        return parts.isEmpty ? nil : parts.joined(separator: " · ")
    }

    private var sheetSubtitle: String {
        switch request.mode {
        case .enable:
            return request.server.isRemote
                ? "Selected agents will use one personal entry, including outside your projects."
                : "Selected agents can start this local command in any folder. Check it before continuing."
        case .editAgents:
            return "Removing an agent gives it back its saved project settings."
        case .disable:
            return "Global entries will be removed. Your original project switches will take effect again."
        }
    }

    // MARK: - Agent Selection

    private var agentSelectionSection: some View {
        let allowedSet = Set(allowedAgents)
        return VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text("Agents")
                    .font(.sectionTitle)
                    .accessibilityAddTraits(.isHeader)
                Spacer()
                Text("\(orderedSelectedAgents.count) of \(allowedAgents.count) selected")
                    .font(.detail)
                    .foregroundStyle(.detail)
                    .monospacedDigit()
            }

            LazyVGrid(columns: [GridItem(.flexible()), GridItem(.flexible())], spacing: 8) {
                ForEach(Agent.connectable, id: \.self) { agent in
                    let isAllowed = allowedSet.contains(agent)
                    let isOn = selectedAgents.contains(agent)
                    AgentToggleRow(
                        agent: agent,
                        isOn: isOn,
                        isAllowed: isAllowed,
                        isDisabled: isApplying || !isAllowed
                    ) {
                        guard isAllowed, !isApplying else { return }
                        if isOn {
                            selectedAgents.remove(agent)
                        } else {
                            selectedAgents.insert(agent)
                        }
                        // Agent selection changed: require fresh opt-in if personal entries exist for the new set.
                        replaceApproved = false
                        applyError = nil
                        staleNotice = nil
                        loadPreview()
                    }
                }
            }

            if orderedSelectedAgents.isEmpty {
                HStack(spacing: 6) {
                    GlyphView(glyph: .problem, size: 12)
                    Text("Select at least one agent to preview global changes.")
                        .font(.detail)
                        .foregroundStyle(.detail)
                }
            }
        }
    }

    // MARK: - Preview Body

    @ViewBuilder
    private var previewBody: some View {
        if targetEnabled, orderedSelectedAgents.isEmpty {
            EmptyView()
        } else if isLoadingPreview && preview == nil {
            SectionCard(padding: 20) {
                HStack(spacing: 12) {
                    ProgressView()
                        .controlSize(.regular)
                    VStack(alignment: .leading, spacing: 2) {
                        Text("Calculating preview…")
                            .font(.cardTitle)
                        Text("Checking agent config files and connected repositories without making changes.")
                            .font(.detail)
                            .foregroundStyle(.detail)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        } else if let previewError {
            bannerCard(
                glyph: .critical,
                title: "Preview Failed",
                detail: previewError
            )
        } else if let preview {
            VStack(alignment: .leading, spacing: 16) {
                if isLoadingPreview {
                    HStack(spacing: 8) {
                        ProgressView().controlSize(.small)
                        Text("Updating preview…")
                            .font(.detail)
                            .foregroundStyle(.detail)
                    }
                }

                // Blockers & actionable file problems (never exposing config/secret values).
                if !preview.hardBlockers.isEmpty {
                    blockersCard(
                        title: preview.hardBlockers.count == 1 ? "One file needs attention" : "\(preview.hardBlockers.count) files need attention",
                        subtitle: "Review these files and refresh the preview. Private values stay hidden.",
                        glyph: .critical,
                        blockers: preview.hardBlockers
                    )
                }

                if targetEnabled && (!preview.replaceableBlockers.isEmpty || replaceApproved) {
                    replaceConsentSection(replaceable: replaceApproved ? approvedEntries : preview.replaceableBlockers)
                } else if !targetEnabled && !preview.replaceableBlockers.isEmpty {
                    blockersCard(
                        title: "File Problems Block Turning Off",
                        subtitle: "Resolve these issues and click Refresh Preview before applying.",
                        glyph: .problem,
                        blockers: preview.replaceableBlockers
                    )
                }

                affectedRepositoriesSection(preview)
                filesSection(preview.files)

                // Additional CLI notes.
                if !preview.notes.isEmpty {
                    SectionCard(padding: 14, tint: .note) {
                        VStack(alignment: .leading, spacing: 6) {
                            Label("Notes", systemImage: "info.circle.fill")
                                .font(.cardTitle)
                                .foregroundStyle(.primary)
                            ForEach(preview.notes, id: \.self) { note in
                                Text(note.withoutBackticks.asSentence)
                                    .font(.detail)
                                    .foregroundStyle(.detail)
                                    .fixedSize(horizontal: false, vertical: true)
                            }
                        }
                    }
                }
            }
        }
    }

    private func blockersCard(title: String, subtitle: String, glyph: StateGlyph, blockers: [GlobalBlocker]) -> some View {
        SectionCard(padding: 16, tint: glyph) {
            VStack(alignment: .leading, spacing: 10) {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    GlyphView(glyph: glyph, size: 14)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(title)
                            .font(.cardTitle)
                            .accessibilityAddTraits(.isHeader)
                        Text(subtitle)
                            .font(.detail)
                            .foregroundStyle(.detail)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }

                VStack(alignment: .leading, spacing: 8) {
                    ForEach(blockers) { blocker in
                        VStack(alignment: .leading, spacing: 2) {
                            HStack(spacing: 6) {
                                Text(Agent.name(of: blocker.agent))
                                    .font(.system(size: 12.5, weight: .semibold))
                                Text((blocker.path as NSString).abbreviatingWithTildeInPath)
                                    .font(.system(size: 12, design: .monospaced))
                                    .foregroundStyle(.detail)
                                    .lineLimit(1)
                                    .truncationMode(.middle)
                                    .textSelection(.enabled)
                                    .help(blocker.path)
                            }
                            Text(blocker.reason.withoutBackticks.asSentence)
                                .font(.detail)
                                .foregroundStyle(.detail)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                        .padding(10)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background {
                            let shape = RoundedRectangle(cornerRadius: 8, style: .continuous)
                            ZStack {
                                shape.fill(.cardFill)
                                shape.strokeBorder(.cardBorder, lineWidth: 1)
                            }
                        }
                    }
                }
            }
        }
    }

    private func replaceConsentSection(replaceable: [GlobalBlocker]) -> some View {
        SectionCard(padding: 16, tint: .problem) {
            VStack(alignment: .leading, spacing: 12) {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    GlyphView(glyph: .problem, size: 14)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(replaceApproved ? "Entries to replace" : "This name is already in use")
                            .font(.cardTitle)
                            .accessibilityAddTraits(.isHeader)
                        Text(replaceApproved
                             ? "Check each entry marked Replace in the file list below."
                             : "Leave the agent unchecked to keep its own settings.")
                            .font(.detail)
                            .foregroundStyle(.detail)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }

                if !replaceable.isEmpty {
                    VStack(alignment: .leading, spacing: 6) {
                        ForEach(replaceable) { blocker in
                            VStack(alignment: .leading, spacing: 2) {
                                HStack(spacing: 6) {
                                    Text(Agent.name(of: blocker.agent))
                                        .font(.system(size: 12.5, weight: .semibold))
                                    Text((blocker.path as NSString).abbreviatingWithTildeInPath)
                                        .font(.system(size: 12, design: .monospaced))
                                        .foregroundStyle(.detail)
                                        .lineLimit(1)
                                        .truncationMode(.middle)
                                        .textSelection(.enabled)
                                        .help(blocker.path)
                                }
                                Text(blocker.reason.withoutBackticks.asSentence)
                                    .font(.detail)
                                    .foregroundStyle(.detail)
                                    .fixedSize(horizontal: false, vertical: true)
                            }
                            .padding(10)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background {
                                let shape = RoundedRectangle(cornerRadius: 8, style: .continuous)
                                ZStack {
                                    shape.fill(.cardFill)
                                    shape.strokeBorder(.cardBorder, lineWidth: 1)
                                }
                            }
                        }
                    }
                }

                Toggle(isOn: Binding(
                    get: { replaceApproved },
                    set: { newValue in
                        guard !isApplying else { return }
                        approvedEntries = newValue ? replaceable : []
                        approvedReview = newValue ? preview?.reviewSHA256 : nil
                        replaceApproved = newValue
                        applyError = nil
                        loadPreview()
                    }
                )) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("I checked the account. Replace these entries.")
                            .font(.system(size: 13, weight: .semibold))
                        Text("The originals return when you turn Global off.")
                            .font(.detail)
                            .foregroundStyle(.detail)
                    }
                }
                .toggleStyle(.checkbox)
                .accessibilityIdentifier("global.replace")
                .disabled(isApplying || isLoadingPreview)
                .padding(.top, 2)
            }
        }
    }

    private func filesSection(_ files: [GlobalFileChange]) -> some View {
        let changing = files.filter { !$0.isUnchanged }
        let unchanged = files.filter(\.isUnchanged)

        return VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text("Files to change")
                    .font(.sectionTitle)
                    .accessibilityAddTraits(.isHeader)
                Spacer()
                Text(changing.isEmpty ? "No file edits" : "\(changing.count) \(changing.count == 1 ? "file" : "files")")
                    .font(.detail)
                    .foregroundStyle(.detail)
                    .monospacedDigit()
            }

            if files.isEmpty {
                SectionCard(padding: 14) {
                    Text("No config files will be modified.")
                        .font(.detail)
                        .foregroundStyle(.detail)
                }
            } else {
                SectionCard(padding: 12) {
                    VStack(alignment: .leading, spacing: 8) {
                        ForEach(changing + unchanged) { file in
                            GlobalFileChangeRow(file: file)
                        }
                    }
                }
            }
        }
    }

    private func affectedRepositoriesSection(_ preview: GlobalServerResult) -> some View {
        let keepers = preview.projectOn
        let off = preview.projectOff
        let unlisted = preview.projectUnlisted
        return VStack(alignment: .leading, spacing: 8) {
            if !keepers.isEmpty || !off.isEmpty || !unlisted.isEmpty {
                Text(targetEnabled ? "When you turn Global off" : "Project settings after this change")
                    .font(.sectionTitle).accessibilityAddTraits(.isHeader)
                SectionCard(padding: 14) {
                    VStack(alignment: .leading, spacing: 10) {
                        if !keepers.isEmpty {
                            projectSummary("On", icon: "checkmark.circle.fill", names: keepers, active: true)
                        }
                        if !off.isEmpty {
                            if !keepers.isEmpty { Divider() }
                            projectSummary("Off", icon: "minus.circle", names: off, active: false)
                        }
                        if !unlisted.isEmpty {
                            if !off.isEmpty || !keepers.isEmpty { Divider() }
                            projectSummary("Not listed", icon: "folder", names: unlisted, active: false)
                        }
                    }
                }
            }
        }
    }

    private func projectSummary(_ label: String, icon: String, names: [String], active: Bool) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            Label(label, systemImage: icon)
                .font(.body.weight(.semibold))
                .foregroundStyle(active ? AnyShapeStyle(.brandInk) : AnyShapeStyle(.detail))
                .frame(width: 100, alignment: .leading)
            if names.count > 4 {
                DisclosureGroup("\(names.count) projects") {
                    Text(names.inWords).frame(maxWidth: .infinity, alignment: .leading)
                        .fixedSize(horizontal: false, vertical: true)
                }.tint(Theme.brand)
            } else {
                Text(names.isEmpty ? "No projects" : names.inWords)
                    .fixedSize(horizontal: false, vertical: true)
            }
        }
    }

    private func bannerCard(glyph: StateGlyph, title: String, detail: String) -> some View {
        SectionCard(padding: 14, tint: glyph) {
            HStack(alignment: .firstTextBaseline, spacing: 10) {
                GlyphView(glyph: glyph, size: 14)
                VStack(alignment: .leading, spacing: 3) {
                    Text(title)
                        .font(.cardTitle)
                        .accessibilityAddTraits(.isHeader)
                        .accessibilityIdentifier("global.feedback")
                    Text(detail)
                        .font(.detail)
                        .foregroundStyle(.detail)
                        .textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
        }
    }

    // MARK: - Footer

    private var footer: some View {
        HStack(spacing: 10) {
            Button {
                staleNotice = nil
                applyError = nil
                replaceApproved = false
                loadPreview()
            } label: {
                Image(systemName: "arrow.clockwise")
                    .frame(width: 24, height: 24)
            }
            .buttonStyle(.bordered)
            .disabled(isLoadingPreview || isApplying || (targetEnabled && orderedSelectedAgents.isEmpty))
            .help("Refresh preview").accessibilityLabel("Refresh preview")
            .accessibilityIdentifier("global.refresh")
            if let status = footerStatusText {
                Text(status).font(.detail).foregroundStyle(.detail)
                    .fixedSize(horizontal: false, vertical: true)
            }
            Spacer(minLength: 6)
            if isApplying { ProgressView().controlSize(.small).accessibilityLabel("Applying change") }
            Button("Cancel", role: .cancel) { dismiss() }
                .keyboardShortcut(.cancelAction).disabled(isApplying)
                .accessibilityIdentifier("global.cancel")
            Button(confirmButtonTitle, action: apply)
                .buttonStyle(ReviewActionStyle())
                .keyboardShortcut(staleNotice == nil && !replaceApproved ? .defaultAction : nil)
                .disabled(!canApply)
                .accessibilityIdentifier("global.confirm")
        }
        .controlSize(.large)
        .padding(.horizontal, 20).padding(.vertical, 12)
        .background(.cardFill)
    }

    private var confirmButtonTitle: String {
        switch request.mode {
        case .enable: return replaceApproved ? "Replace and Turn On" : "Turn On Global"
        case .editAgents: return replaceApproved ? "Replace and Update" : "Update Agents"
        case .disable: return "Turn Off Global"
        }
    }

    private var footerStatusText: String? {
        if isApplying { return "Applying changes…" }
        if isLoadingPreview { return "Loading preview…" }
        if previewError != nil { return "Preview failed" }
        if preview?.isBlocked == true {
            return preview?.canUnblockWithReplace == true && targetEnabled
                ? "Review existing entries"
                : "Check the files above"
        }
        if request.mode == .editAgents && preview?.files.allSatisfy(\.isUnchanged) == true {
            return "Choose different agents to update"
        }
        if canApply { return "A backup is saved first" }
        return nil
    }

    // MARK: - Preview & Apply Actions

    private func loadPreview() {
        previewTask?.cancel()
        previewGeneration += 1
        let generation = previewGeneration
        let key = currentKey

        guard !key.enabled || !key.agents.isEmpty else {
            isLoadingPreview = false
            preview = nil
            previewKey = nil
            previewError = nil
            return
        }

        isLoadingPreview = true
        previewError = nil

        previewTask = Task {
            do {
                let result = try await store.previewGlobal(
                    server: key.server,
                    enabled: key.enabled,
                    agents: key.agents,
                    replace: key.replace
                )
                guard !Task.isCancelled, generation == previewGeneration else { return }
                if key.replace {
                    let reviewed = Set(approvedEntries.map { "\($0.agent)|\($0.path)" })
                    let replacing = Set(result.files.filter { $0.kind == .replace }.map { "\($0.agent)|\($0.path)" })
                    if approvedReview?.isEmpty != false || reviewed != replacing || approvedReview != result.reviewSHA256 {
                        replaceApproved = false
                        approvedEntries = []
                        staleNotice = "The personal entries changed. Check them again before replacing them."
                        loadPreview()
                        return
                    }
                }
                preview = result
                previewKey = key
                isLoadingPreview = false
            } catch is CancellationError {
                return
            } catch {
                guard !Task.isCancelled, generation == previewGeneration else { return }
                preview = nil
                previewKey = nil
                staleNotice = nil
                previewError = store.describe(error).asSentence
                isLoadingPreview = false
            }
        }
    }

    private func apply() {
        guard canApply, let currentPreview = preview, previewKey == currentKey else { return }
        let appliedReplace = targetEnabled && replaceApproved
        isApplying = true
        applyError = nil
        staleNotice = nil

        Task {
            let outcome = await store.applyGlobal(preview: currentPreview, replaceApproved: appliedReplace).value
            isApplying = false
            switch outcome {
            case .applied:
                dismiss()
            case let .blocked(blockedResult):
                replaceApproved = false
                approvedEntries = []
                preview = blockedResult
                previewKey = currentKey
                if blockedResult.isBlocked {
                    applyError = "One or more files now block this change. Review the issues above before trying again."
                }
            case let .stalePreview(message):
                // Files or settings changed since this preview was calculated. Reset opt-in consent and re-preview.
                replaceApproved = false
                staleNotice = message.asSentence + " Review the updated preview below before applying."
                loadPreview()
            case let .failed(message):
                applyError = message.asSentence
            }
        }
    }

    private func announce(_ text: String) {
        var speech = AttributedString(text)
        speech.accessibilitySpeechAnnouncementPriority = .high
        AccessibilityNotification.Announcement(speech).post()
    }
}

/// AppKit can draw disabled text over the same dark accent as an enabled
/// button. Give unavailable actions a neutral surface and a dashed outline.
private struct ReviewActionStyle: ButtonStyle {
    @Environment(\.isEnabled) private var enabled
    @Environment(\.colorSchemeContrast) private var contrast

    func makeBody(configuration: Configuration) -> some View {
        let shape = RoundedRectangle(cornerRadius: Theme.controlRadius, style: .continuous)
        configuration.label
            .font(.body.weight(.semibold))
            .padding(.horizontal, 14)
            .frame(minHeight: 36)
            .foregroundStyle(enabled ? AnyShapeStyle(.white) : AnyShapeStyle(.detail))
            .background {
                if enabled {
                    shape.fill(Theme.brand)
                    if configuration.isPressed { shape.fill(.black.opacity(0.16)) }
                } else {
                    shape.fill(Color.primary.opacity(0.055))
                    shape.strokeBorder(.cardBorder, style: StrokeStyle(lineWidth: contrast == .increased ? 1.5 : 1, dash: [4, 3]))
                }
            }
            .contentShape(shape)
    }
}

/// The lock and the word “Unavailable” convey state without fading the text.
private struct AgentChoiceStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label.opacity(configuration.isPressed ? 0.8 : 1)
    }
}

/// Wide, easy-to-click agent toggle row inside the Global review sheet.
private struct AgentToggleRow: View {
    let agent: String
    let isOn: Bool
    let isAllowed: Bool
    let isDisabled: Bool
    let toggle: () -> Void

    @State private var isHovered = false
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast

    var body: some View {
        Button(action: toggle) {
            HStack(spacing: 10) {
                Image(systemName: !isAllowed ? "lock.fill" : isOn ? "checkmark.square.fill" : "square")
                    .font(.system(size: 16, weight: .semibold))
                    .foregroundStyle(isOn ? AnyShapeStyle(.brandInk) : AnyShapeStyle(.detail))
                    .accessibilityHidden(true)

                Text(Agent.name(of: agent))
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(isAllowed ? AnyShapeStyle(.primary) : AnyShapeStyle(.detail))

                Spacer(minLength: 8)

                if !isAllowed {
                    Text("Unavailable")
                        .font(.detail)
                        .foregroundStyle(.detail)
                }
            }
            .padding(.horizontal, 12)
            .frame(maxWidth: .infinity, minHeight: 38, alignment: .leading)
            .background {
                let shape = RoundedRectangle(cornerRadius: Theme.controlRadius, style: .continuous)
                ZStack {
                    shape.fill(isOn ? AnyShapeStyle(.brandWash) : (isHovered && !isDisabled ? AnyShapeStyle(.cardHoverFill) : AnyShapeStyle(.cardFill)))
                    shape.strokeBorder(
                        isOn
                            ? (contrast == .increased ? Theme.brand : Theme.brand.opacity(0.35))
                            : CardBorderStyle.color(colorScheme: colorScheme, contrast: contrast),
                        lineWidth: contrast == .increased ? 1.5 : 1
                    )
                }
            }
            .contentShape(RoundedRectangle(cornerRadius: Theme.controlRadius, style: .continuous))
        }
        .buttonStyle(AgentChoiceStyle())
        .disabled(isDisabled)
        .onHover { isHovered = $0 }
        .accessibilityIdentifier("global.agent.\(agent)")
        .accessibilityLabel(Agent.name(of: agent))
        .accessibilityValue(!isAllowed ? "Not allowed" : isOn ? "Selected" : "Not selected")
        .accessibilityAddTraits(.isButton)
    }
}

/// One planned config file action row inside the Global review sheet.
private struct GlobalFileChangeRow: View {
    let file: GlobalFileChange
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            actionBadge
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 6) {
                    Text(Agent.name(of: file.agent))
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(file.isUnchanged ? AnyShapeStyle(.detail) : AnyShapeStyle(.primary))
                    if let repo = file.repo, !repo.isEmpty {
                        Text(repo)
                            .font(.system(size: 11.5, weight: .medium))
                            .foregroundStyle(.detail)
                            .padding(.horizontal, 6)
                            .padding(.vertical, 1)
                            .background {
                                Capsule()
                                    .fill(Color.primary.opacity(colorScheme == .dark ? 0.08 : 0.05))
                            }
                    } else {
                        Text("Global config")
                            .font(.system(size: 11.5))
                            .foregroundStyle(.detail)
                    }
                }
                Text((file.path as NSString).abbreviatingWithTildeInPath)
                    .font(.system(size: 12, design: .monospaced))
                    .foregroundStyle(.detail)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .textSelection(.enabled)
                    .help(file.path)
            }
            Spacer(minLength: 0)
        }
        .padding(.vertical, 4)
        .accessibilityElement(children: .combine)
    }

    private var actionBadge: some View {
        let style: (symbol: String, title: String, color: Color) = {
            switch file.kind {
            case .add: return ("plus.circle.fill", "Add", StateGlyph.fine.color)
            case .replace: return ("arrow.triangle.2.circlepath.circle.fill", "Replace", StateGlyph.problem.color)
            case .remove: return ("minus.circle.fill", "Remove", StateGlyph.problem.color)
            case .restore: return ("arrow.uturn.backward.circle.fill", "Restore", Theme.brand)
            case .update: return ("pencil.circle.fill", "Update", Theme.brand)
            case .unchanged: return ("minus.circle", "Unchanged", .secondary)
            case nil: return ("circle.fill", file.action.capitalized, .secondary)
            }
        }()

        return HStack(spacing: 4) {
            Image(systemName: style.symbol)
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(style.color)
                .accessibilityHidden(true)
            Text(style.title)
                .font(.system(size: 11.5, weight: .semibold))
                .foregroundStyle(file.isUnchanged ? AnyShapeStyle(.detail) : AnyShapeStyle(.primary))
        }
        .frame(width: 90, alignment: .leading)
    }
}

extension GlobalReviewSheet {
    package init(server: CatalogServerRow, enabled: Bool) {
        self.init(request: GlobalReviewRequest(server: server, mode: enabled ? (server.isGlobal ? .editAgents : .enable) : .disable))
    }
}
