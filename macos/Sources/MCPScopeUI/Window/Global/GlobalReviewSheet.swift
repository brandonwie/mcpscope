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
struct GlobalReviewSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast

    let request: GlobalReviewRequest

    @State private var selectedAgents: Set<String> = []
    @State private var replaceApproved = false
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
        return true
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            header
            Divider()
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
            }
            Divider()
            footer
        }
        .frame(width: 580, height: targetEnabled ? 590 : 480)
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
        .onChange(of: applyError) { _, newValue in
            guard let newValue else { return }
            announce(newValue)
        }
        .onChange(of: staleNotice) { _, newValue in
            guard let newValue else { return }
            announce(newValue)
        }
    }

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
        case .enable: return "Turn On \(request.server.name) Globally"
        case .editAgents: return "Update Global Agents for \(request.server.name)"
        case .disable: return "Turn Off \(request.server.name) Globally"
        }
    }

    private var sheetSubtitle: String {
        switch request.mode {
        case .enable:
            return "Choose which agents receive \(request.server.name) globally and review every config file change before applying."
        case .editAgents:
            return "Add or remove agents for \(request.server.name) globally and review the resulting config file changes."
        case .disable:
            return "Review which global entries will be removed and which repositories will keep \(request.server.name) on via project settings."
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

            VStack(spacing: 6) {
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
                        title: preview.hardBlockers.count == 1 ? "1 File Problem Blocks This Change" : "\(preview.hardBlockers.count) File Problems Block This Change",
                        subtitle: "Resolve these file issues first, then click Refresh Preview. No values are read or shown.",
                        glyph: .critical,
                        blockers: preview.hardBlockers
                    )
                }

                if targetEnabled && (!preview.replaceableBlockers.isEmpty || replaceApproved) {
                    replaceConsentSection(replaceable: preview.replaceableBlockers)
                } else if !targetEnabled && !preview.replaceableBlockers.isEmpty {
                    blockersCard(
                        title: "File Problems Block Turning Off",
                        subtitle: "Resolve these issues and click Refresh Preview before applying.",
                        glyph: .problem,
                        blockers: preview.replaceableBlockers
                    )
                }

                // Planned file changes.
                filesSection(preview.files)

                // Affected repositories & project_on keepers.
                affectedRepositoriesSection(preview)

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
                        Text(replaceApproved ? "Personal Entries Approved for Replacement" : "Existing Personal Entries Found")
                            .font(.cardTitle)
                            .accessibilityAddTraits(.isHeader)
                        Text(replaceApproved
                             ? "MCPScope will back up and replace the eligible personal entries listed below."
                             : "These agent files already define a personal entry for \(request.server.name). MCPScope will not overwrite them unless you explicitly approve replacement below.")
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
                        replaceApproved = newValue
                        applyError = nil
                        loadPreview()
                    }
                )) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("Replace eligible existing personal entries for \(request.server.name)")
                            .font(.system(size: 13, weight: .semibold))
                        Text("MCPScope saves a backup first so you can undo this change later.")
                            .font(.detail)
                            .foregroundStyle(.detail)
                    }
                }
                .toggleStyle(.checkbox)
                .disabled(isApplying)
                .padding(.top, 2)
            }
        }
    }

    private func filesSection(_ files: [GlobalFileChange]) -> some View {
        let changing = files.filter { !$0.isUnchanged }
        let unchanged = files.filter(\.isUnchanged)

        return VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text("Planned Config Changes")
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
        let repoFileSlugs = Array(Set(preview.files.compactMap { $0.repo?.isEmpty == false ? $0.repo : nil })).sorted()
        let keepers = preview.projectOn

        return VStack(alignment: .leading, spacing: 8) {
            Text("Affected Repositories")
                .font(.sectionTitle)
                .accessibilityAddTraits(.isHeader)

            SectionCard(padding: 14) {
                VStack(alignment: .leading, spacing: 10) {
                    if !targetEnabled {
                        if keepers.isEmpty {
                            HStack(alignment: .firstTextBaseline, spacing: 8) {
                                Image(systemName: "checkmark.circle")
                                    .font(.system(size: 13, weight: .semibold))
                                    .foregroundStyle(.detail)
                                    .accessibilityHidden(true)
                                Text("No repository keeps \(request.server.name) on individually. Turning Global off stops it everywhere.")
                                    .font(.system(size: 13))
                                    .foregroundStyle(.detail)
                                    .fixedSize(horizontal: false, vertical: true)
                            }
                        } else {
                            VStack(alignment: .leading, spacing: 4) {
                                HStack(spacing: 6) {
                                    Image(systemName: "folder.fill")
                                        .font(.system(size: 12.5, weight: .semibold))
                                        .foregroundStyle(.brandInk)
                                        .accessibilityHidden(true)
                                    Text("Stays on in \(keepers.inWords)")
                                        .font(.system(size: 13, weight: .semibold))
                                }
                                Text("These repositories have their own project setting turned on, so \(request.server.name) stays active there after Global is turned off.")
                                    .font(.detail)
                                    .foregroundStyle(.detail)
                                    .fixedSize(horizontal: false, vertical: true)
                            }
                        }
                    } else if !keepers.isEmpty {
                        HStack(alignment: .firstTextBaseline, spacing: 8) {
                            Image(systemName: "folder.fill")
                                .font(.system(size: 12.5, weight: .semibold))
                                .foregroundStyle(.brandInk)
                                .accessibilityHidden(true)
                            Text("Already on in \(keepers.inWords). Their repository settings are preserved if you later turn Global off.")
                                .font(.system(size: 13))
                                .foregroundStyle(.detail)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                    }

                    if !repoFileSlugs.isEmpty {
                        HStack(alignment: .firstTextBaseline, spacing: 8) {
                            Image(systemName: "doc.badge.gearshape")
                                .font(.system(size: 12.5, weight: .semibold))
                                .foregroundStyle(.detail)
                                .accessibilityHidden(true)
                            Text("Repository config files updated: \(repoFileSlugs.inWords).")
                                .font(.system(size: 13))
                                .foregroundStyle(.detail)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                    } else if targetEnabled && keepers.isEmpty {
                        Text("No repository config files need changes. Connected repositories using the selected agents will inherit \(request.server.name) from Global.")
                            .font(.system(size: 13))
                            .foregroundStyle(.detail)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }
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
                loadPreview()
            } label: {
                Label("Refresh Preview", systemImage: "arrow.clockwise")
            }
            .buttonStyle(.bordered)
            .disabled(isLoadingPreview || isApplying || (targetEnabled && orderedSelectedAgents.isEmpty))
            .help("Re-check agent config files and regenerate the plan")

            if let statusText = footerStatusText {
                Text(statusText)
                    .font(.detail)
                    .foregroundStyle(.detail)
                    .lineLimit(1)
                    .truncationMode(.tail)
            }

            Spacer(minLength: 8)

            if isApplying {
                ProgressView()
                    .controlSize(.small)
                    .accessibilityLabel("Applying global change")
            }

            Button("Cancel", role: .cancel) { dismiss() }
                .keyboardShortcut(.cancelAction)
                .disabled(isApplying)

            Button(confirmButtonTitle, action: apply)
                .buttonStyle(.borderedProminent)
                .keyboardShortcut(staleNotice == nil && !replaceApproved ? .defaultAction : nil)
                .disabled(!canApply)
        }
        .padding(.horizontal, 20)
        .padding(.vertical, 14)
        .background(.cardFill)
    }

    private var confirmButtonTitle: String {
        switch request.mode {
        case .enable: return replaceApproved ? "Replace and Turn On" : "Turn On Globally"
        case .editAgents: return replaceApproved ? "Replace and Update" : "Update Global Agents"
        case .disable: return "Turn Off Globally"
        }
    }

    private var footerStatusText: String? {
        if isApplying { return "Applying changes…" }
        if isLoadingPreview { return "Loading preview…" }
        if previewError != nil { return "Preview failed" }
        if preview?.isBlocked == true {
            return preview?.canUnblockWithReplace == true && targetEnabled
                ? "Approve replacement or resolve files"
                : "Blocked — resolve file issues above"
        }
        if canApply { return "Creates backup first" }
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
                preview = result
                previewKey = key
                isLoadingPreview = false
            } catch is CancellationError {
                return
            } catch {
                guard !Task.isCancelled, generation == previewGeneration else { return }
                preview = nil
                previewKey = nil
                previewError = error.localizedDescription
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
                Image(systemName: isOn ? "checkmark.square.fill" : "square")
                    .font(.system(size: 16, weight: .semibold))
                    .foregroundStyle(isOn ? AnyShapeStyle(.brandInk) : AnyShapeStyle(.detail))
                    .accessibilityHidden(true)

                Text(Agent.name(of: agent))
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(isAllowed ? AnyShapeStyle(.primary) : AnyShapeStyle(.detail))

                Spacer(minLength: 8)

                if !isAllowed {
                    Text("Not allowed for this server")
                        .font(.detail)
                        .foregroundStyle(.detail)
                } else {
                    Text(isOn ? "Selected" : "Not selected")
                        .font(.detail)
                        .foregroundStyle(isOn ? AnyShapeStyle(.brandInk) : AnyShapeStyle(.detail))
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
        .buttonStyle(.plain)
        .disabled(isDisabled)
        .onHover { isHovered = $0 }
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
