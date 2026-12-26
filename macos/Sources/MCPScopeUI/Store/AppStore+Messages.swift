import Foundation
import MCPScopeCore

// MARK: - Notices

extension AppStore {
    /// Removes a notice before its time is over.
    public func dismiss(_ notice: Notice) {
        notices.removeAll { $0.id == notice.id }
    }

    /// Asks if the change behind this notice should be undone. Offer it when `notice.backupID` is not nil. Older
    /// changes are in the Backups section.
    ///
    /// Each kind of change leaves something else behind after an undo, so this first reads the backup that MCPScope
    /// made before the change. The task ends when the question is there.
    @discardableResult
    public func askToUndo(_ notice: Notice) -> Task<Void, Never> {
        // The first click still looks for the backup, or the restore runs already.
        guard let id = notice.backupID, !isPending(.backup(id)) else { return Task {} }
        begin(.backup(id))
        return Task {
            if backup(id) == nil { await loadBackups().value }
            end(.backup(id))
            askToRestore(id, backup(id).map { RestoreQuestion($0, isUndo: true) } ?? .undo)
        }
    }

    private func backup(_ id: String) -> BackupRecord? { backups.value?.first { $0.id == id } }

    func post(_ kind: Notice.Kind, _ text: String, detail: String? = nil, about item: PendingItem? = nil,
              backupID: String? = nil, review: String? = nil) {
        removeNotices(about: item)
        let undo = backupID.flatMap { $0.isEmpty ? nil : $0 }
        let notice = Notice(kind: kind, text: text, detail: detail?.withoutBackticks, item: item, backupID: undo, review: review)
        notices.append(notice)
        // An error waits for the user, so an older message of another kind goes first.
        if notices.count > 4 { notices.remove(at: notices.dropLast().firstIndex { $0.kind != .error } ?? 0) }
        let life: Duration
        switch kind {
        case .error: return
        case .success: life = timing.success
        case .info: life = timing.info
        case .warning: life = timing.warning
        }
        Task {
            try? await Task.sleep(for: undo == nil && review == nil && !notice.namesRepair ? life : max(life, timing.undo))
            dismiss(notice)
        }
    }

    /// A newer message about the same thing replaces the older one.
    func removeNotices(about item: PendingItem?) {
        guard let item, notices.contains(where: { $0.item == item }) else { return }
        notices.removeAll { $0.item == item }
    }

    /// These problems are gone, no matter who has repaired them. So nobody needs to know any more why an earlier
    /// try has failed.
    func removeErrors(aboutSolved problems: [AttentionItem]) {
        let items = Set(problems.flatMap(\.pendingItems)), written = Set(problems.filter { $0.missesConfigFiles || $0.isAboutConfigFiles }.compactMap(\.repo))
        func isOld(_ notice: Notice) -> Bool {
            notice.kind == .error && (notice.item.map(items.contains) == true || notice.review.map(written.contains) == true)
        }
        if notices.contains(where: isOld) { notices.removeAll(where: isOld) }
        for slug in written { refusedFiles[slug] = nil }
    }

    func report(_ error: any Error, as failure: String, about item: PendingItem) {
        guard !(error is CancellationError) else { return }
        explain(.error, failure + ".", describe(error), about: item)
    }

    /// The settings have the switch. A file and the service can fall behind independently.
    func warn(_ done: String, about item: PendingItem, after result: ToggleResult) {
        let starts = result.render?.files.filter(\.stillStarts) ?? []
        let reasons = [result.problem, result.outdated].compactMap { $0?.withCapital.withoutCommands } + starts.map(\.line)
        guard !reasons.isEmpty else { return }
        let missing = result.problem != nil ? "the service has not confirmed the change"
            : result.outdated != nil ? "not every config file is up to date" : "an agent still starts it"
        explain(.warning, "\(done), but \(missing).", reasons.joined(separator: "\n"), about: item)
    }

    private func explain(_ kind: Notice.Kind, _ text: String, _ reason: String, about item: PendingItem) {
        let review = repoToReview(for: item, after: reason)
        post(kind, text, detail: singleFile(review == nil ? reason : withoutRepairs(reason)), about: item, review: review)
    }

    /// Review does what the command behind a file or in the last line says.
    private func withoutRepairs(_ text: String) -> String {
        text.replacing(#/ Repair it with: mcpscope adopt [^\n]+/#, with: "")
            .replacing(#/\nTo (let|use) [^\n]+: mcpscope adopt [^\n]+/#, with: "")
    }

    /// A single file needs no line of its own.
    private func singleFile(_ text: String) -> String {
        text.replacing("MCPScope may not change this file:\n  ", with: "MCPScope may not change this file: ")
            .replacing(#/^MCPScope may not change these config files, so nothing changed:\n  ([^\n]+)$/#) {
                "MCPScope may not change this config file, so nothing changed: \($0.1)"
            }
    }

    /// The repo that this is about. When the tool names the command that connects it again, the Connect page can do the same.
    private func repoToReview(for item: PendingItem, after text: String) -> String? {
        guard text.contains("mcpscope adopt ") else { return nil }
        switch item {
        case let .repo(slug), let .serverInRepo(_, slug): return repo(slug)?.slug
        default: return nil
        }
    }

    /// The text of an error without the "mcpscope:" that the CLI puts in front. A change can explain itself before that line,
    /// and the user has read the explanation in the question.
    func describe(_ error: any Error) -> String {
        let text = error.localizedDescription.trimmingCharacters(in: .whitespacesAndNewlines)
        return text.firstMatch(of: #/^mcpscope: /#.anchorsMatchLineEndings()).map { String(text[$0.range.upperBound...]) } ?? text
    }
}

// MARK: - Questions

extension AppStore {
    /// Runs the action of the question. Pass the value that the dialog showed: SwiftUI can clear the
    /// binding of a dialog before it calls the button's action.
    public func accept(_ question: Confirmation) {
        guard question.id != acceptedConfirmation else { return }
        acceptedConfirmation = question.id
        if confirmation?.id == question.id { cancelConfirmation() }
        question.action()
    }

    /// Closes the open question without its action.
    public func cancelConfirmation() {
        confirmation = nil
        askNext()
    }

    /// A question can come late, when the CLI has answered. While a form or the folder picker is open, macOS keeps it back until
    /// that is closed. While another question is open, it waits here.
    /// - Parameter news: What `whatChanged(since:)` has found after the last answer. The question then comes once more.
    func ask(_ title: String, _ message: String, after news: String? = nil, command: String? = nil, button: String,
             isDestructive: Bool = false, about item: PendingItem, action: @escaping @MainActor () -> Void) {
        // The panel cannot show a question: a dialog takes the focus from the panel, and that closes it.
        let isInWindow = visible.contains(.window) && !visible.contains(.panel)
        if !isInWindow { show(place(of: item)) }
        guard !questions.contains(where: { $0.title == title && $0.item == item }) else { return }
        waitingQuestions.append(Confirmation(title: title, message: (news.map { $0 + "\n\n" } ?? "") + message, command: command, button: button,
                                             isDestructive: isDestructive, hasNews: news != nil, item: item, action: action))
        askNext()
    }

    /// The open question and those that wait behind it.
    var questions: [Confirmation] { [confirmation].compactMap { $0 } + waitingQuestions }

    /// Only when the window has let go of the last question. Otherwise macOS keeps the text of that one on the screen and gives it
    /// the button of the new one.
    func askNext() {
        guard confirmation == nil, drawnQuestion == nil, !waitingQuestions.isEmpty else { return }
        confirmation = waitingQuestions.removeFirst()
    }

    private func place(of item: PendingItem) -> Route {
        switch item {
        case let .serverInRepo(_, slug), let .codexTrust(slug): return .repos(slug)
        case let .server(name): return .servers(name)
        case let .repo(id): return repo(id) == nil ? .connect : .repos(id)
        case let .backup(id): return .backups(id)
        case .global(.importing): return .connect
        case .global: return route
        }
    }
}

// MARK: - Attention

extension AppStore {
    /// Repairs a problem with one click: starts the service, signs in, resumes the server. For a problem
    /// that needs more from the user it opens the window at the right place.
    public func fix(_ item: AttentionItem) {
        if let slug = item.ignoredByCodex, !item.wouldStopCodex { return askToLetCodexUse(slug, about: item) }
        switch (item.action, item.server, item.repo) {
        case (.startService, _, _): startService()
        case (.restartService, _, _): restartService()
        case let (.signIn, server?, _): signIn(to: server)
        case let (.resume, server?, _): setPaused(false, server: server)
        case let (.setHeader, server?, _): enterKey(of: server)
        case let (.removeRepo, _, repo?): askToDisconnect(repo, removingFiles: false)
        case (.moveData, _, _): askToMoveData()
        case let (_, server?, _): show(.servers(server))
        case let (_, _, repo?): show(.repos(repo))
        default: show(.health)
        }
    }

    /// True while `fix(_:)` works on this item.
    public func isFixing(_ item: AttentionItem) -> Bool {
        if let slug = item.ignoredByCodex { return isPending(.codexTrust(slug)) }
        guard !item.isRemark else { return false }
        switch (item.action, item.server, item.repo) {
        case (.startService, _, _), (.restartService, _, _): return isPending(.global(.service))
        case (.moveData, _, _): return isPending(.global(.migration))
        case let (_, server?, _): return isPending(.server(server)) || isSigningIn(to: server)
        case let (_, _, repo?): return isPending(.repo(repo))
        default: return false
        }
    }
}

// MARK: - Navigation

extension AppStore {
    /// Opens the main window at this place, or the settings window, and brings it to the front.
    ///
    /// Returns false when a form or a question is open in the window. Then the window only comes to the front and
    /// stays where it is: another page would close the form, and what the user has typed in it would be gone.
    @discardableResult
    public func show(_ route: Route) -> Bool {
        guard route != .settings else {
            host?.openSettings()
            return true
        }
        let isFree = host?.hasOpenSheet != true
        if isFree { self.route = route }
        host?.openWindow()
        return isFree
    }

    /// Opens the form for the key of a server on its page. When another form is open, this only brings it to the front.
    func enterKey(of server: String) {
        if show(.servers(server)) { keyRequest = server }
    }

    /// Opens Connect with this repository, so that the user can review its files and connect it again.
    func review(_ repo: RepoRow) { review(folder: repo.fullPath) }

    /// When a form is open, this only brings it to the front: the page behind it keeps what it has found.
    func review(folder: String) {
        if show(.connect) { scan(folder: URL(fileURLWithPath: folder)) }
    }

    /// Follows a `mcpscope://` link. A link that the app does not know opens the overview. Any web page
    /// can open such a link, so this only navigates.
    public func open(_ link: URL) {
        show(Route(link: link) ?? .overview)
    }

    /// The command that does the same in the terminal as the main control of this item does now: the
    /// switch, pause or resume, sign in. "Copy Command" puts it on the clipboard. An `AttentionItem` has
    /// its own `command`.
    public func command(for item: PendingItem) -> String? {
        switch item {
        case let .serverInRepo(server, slug):
            let isOn = repo(slug)?.servers.first { $0.name == server }?.enabled ?? false
            return "mcpscope \(isOn ? "off" : "on") \(server) --repo \(slug)"
        case let .server(name):
            guard let server = server(name) else { return nil }
            return "mcpscope \(server.isPaused ? "resume" : server.signIn == .required ? "login" : "pause") \(name)"
        case let .repo(id):
            return repo(id) == nil ? "mcpscope adopt '\(id.replacingOccurrences(of: "'", with: "'\\''"))'" : "mcpscope status --repo \(id)"
        case let .codexTrust(slug): return "mcpscope trust \(slug)"
        case let .backup(id): return "mcpscope restore \(id)"
        case .global(.refresh): return "mcpscope status"
        case .global(.service): return "mcpscope service restart"
        case .global(.cache): return "mcpscope cache clear"
        case .global(.importing): return "mcpscope onboard"
        case .global(.migration): return "mcpscope migrate-home"
        case .global(.configFiles): return "mcpscope render"
        case .global(.commandLineTool): return nil
        }
    }
}

extension AttentionItem {
    /// What a try to repair this can be about. When the try fails, the error has one of these items.
    var pendingItems: [PendingItem] {
        if let ignoredByCodex { return [.codexTrust(ignoredByCodex)] }
        if isRemark { return [] }
        if let server { return [.server(server)] }
        if let repo { return [.repo(repo)] }
        return [.global(.service), .global(.migration)]
    }

    /// Some config files of `repo` could not be written. The servers are fine, but agents in these folders miss them.
    var missesConfigFiles: Bool { code == "files_not_written" }

    /// The button that does what the command does, when the command is about the config files of `repo`: an agent there has an old
    /// key, or Git sees the access token of MCPScope in one. Nil for any other command, because the app runs none in a terminal.
    var fileRepair: TestProblem.Repair? {
        guard repo != nil else { return nil }
        return command.hasPrefix("mcpscope adopt ") ? .review : command.hasPrefix("mcpscope render") ? .rewriteFiles : nil
    }

    /// The title for the button that calls `AppStore.fix(_:)`.
    public var buttonTitle: String {
        switch action {
        case .startService: return "Start"
        case .restartService: return "Restart"
        case .signIn: return "Sign In"
        case .resume: return "Resume"
        case .setHeader: return "Enter Key…"
        case .removeRepo: return "Disconnect…"
        case .moveData: return "Move Data…"
        case nil: return ignoredByCodex == nil || wouldStopCodex ? "Show Details" : "Let Codex Use It…"
        }
    }
}
