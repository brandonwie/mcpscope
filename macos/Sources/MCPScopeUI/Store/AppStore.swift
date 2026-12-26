import Foundation
import MCPScopeCore
import Observation

/// The one state of the app. The menu bar panel, the main window and the settings show the same instance.
///
/// ## Reading
///
/// Read the properties in the `body` of a view. The store sets a property only when its content is
/// different, so a view redraws only for what it reads.
///
/// - `repos`, `servers`, `attention` and `cache` already contain the switches that the user has just
///   flipped. Show them as they are, and never keep a copy in `@State`.
/// - Never grey out or block a view because the store refreshes. Refreshes in the background are
///   silent. `isPending(_:)` names the one control that has work in progress.
/// - Results that somebody has to ask for (`health`, `backups`, `scan`, …) are `Loadable`: the old
///   value stays while a new one loads.
///
/// ## Changing
///
/// Call a method. It returns at once, so the action of a button or the setter of a toggle can call it
/// directly. Changes run one after the other in the order of the calls, and none is ever dropped. Before the app quits, it
/// waits for them with `finishChanges()`.
///
/// - A switch (`setServer`, `setPaused`, `setKeepsRunning`, …) shows its new position at once. When the
///   change fails, the switch goes back and an error notice says why.
/// - A method that starts with `ask` changes nothing yet. It fills `confirmation`, and the action runs
///   when the user accepts it. `setServer`, `connect` and `importSelected` also ask when there is a
///   risk. Only the main window shows a question, so a question from the panel opens the window.
/// - The task that a method returns ends after the change and the refresh that follows it. Views ignore
///   it. Tests wait for it.
///
/// Reading commands such as `loadHealth()` wait for the changes that were asked for before them.
/// They do not hold up later changes.
///
/// ## Staying current
///
/// After `start()` the store listens to `mcpscope events` and reads the status about 100 ms after each
/// change, no matter if the app, the CLI or an agent made it. While there is no event stream
/// (`connection` is not `.live`) it reads the status on a slow timer. It also reads it when a surface
/// appears, so call `surfaceAppeared(_:)` and `surfaceDisappeared(_:)`.
@MainActor
@Observable
public final class AppStore {

    // MARK: - State

    /// The connected repos with their servers, sorted by slug.
    public internal(set) var repos: [RepoRow] = []
    /// The catalog: every server that MCPScope knows, sorted by name.
    public internal(set) var servers: [CatalogServerRow] = []
    /// What needs the user, most severe first. Repair an item with `fix(_:)`.
    public internal(set) var attention: [AttentionItem] = []
    /// The cache of read-only results. Nil while the service does not answer.
    public internal(set) var cache: CacheStats?
    /// The last status as a whole, for its versions and paths. It changes more often than `repos` and
    /// `servers`, so a list should read those. Nil until the first status is there.
    public internal(set) var snapshot: StatusSnapshot?
    /// The registration of the background service. Nil when this app cannot have one.
    public internal(set) var service: ServiceStatus?
    /// The `mcpscope` command in the user's shell. Nil until the first refresh.
    public internal(set) var cliLink: CLILinkStatus?

    /// Why the last refresh failed. Nil after a refresh that worked. The other properties still hold the
    /// last state that could be read.
    public internal(set) var loadError: String?
    /// When the state was read last.
    public internal(set) var lastUpdated: Date?
    /// How the store learns about changes.
    public internal(set) var connection: Connection = .connecting
    /// The app starts or restarts the service at this moment.
    public var isServiceStarting: Bool { serviceStarts > 0 }
    /// The starts that wait or run. Two can overlap, because the user can click Restart while the app still launches.
    var serviceStarts = 0
    /// The service has started a moment ago. A server that it does not know yet is no problem then.
    public private(set) var isServiceNew = false

    // MARK: - Results

    /// The repos in the last scanned folder. Start with `scan(folder:)` or `chooseFolder()`.
    public internal(set) var scan = Loadable<FolderScan>()
    /// The folder of the scan that runs now or has ended last, also when it has failed.
    public internal(set) var scannedFolder: URL?
    /// The servers in the global configs of the agents, with the user's selection. See `loadImports()`.
    public internal(set) var imports = Loadable<ImportDraft>()
    /// The checks of `mcpscope doctor`. See `loadHealth()`.
    public internal(set) var health = Loadable<DoctorReport>()
    /// The config files that MCPScope keeps for the agents, and what is wrong with them. See
    /// `loadConfigFiles()`.
    public internal(set) var configFiles = Loadable<ConfigFilesReport>()
    /// Servers that agents get in the connected repos without MCPScope. See `loadAudit()`.
    public internal(set) var audit = Loadable<AuditReport>()
    /// The saved config files, newest first. See `loadBackups()`.
    public internal(set) var backups = Loadable<[BackupRecord]>()
    /// The versions of the parts of MCPScope. See `loadVersions()`.
    public internal(set) var versions = Loadable<VersionInfo>()
    var connectionTests: [ServerInRepo: ConnectionTest] = [:]
    /// The config files that the last rewrite of a repo has left alone, by slug. See `rewriteConfigFiles(of:)`.
    var refusedFiles: [String: [ConfigFile]] = [:]
    /// Config files where a switch kept an edited entry so an agent still starts a server that is off, by slug.
    var toggleStarts: [String: [ConfigFile]] = [:]

    /// The requests of the agents. It is an object of its own, so that a busy feed redraws only the
    /// views that show it.
    public let activity = ActivityLog()

    // MARK: - Messages and navigation

    /// The last switch or pause, for Undo. Nil after a minute and after `undoLastSwitch()`.
    public var lastSwitch: SwitchUndo? { switches.last }
    /// The switches of the last minute, oldest first. One that fails goes, and the one before it is the last again.
    var switches: [SwitchUndo] = []
    /// The switch whose message the user has seen. It must not come back on the next page. Undo still works.
    var seenSwitch: SwitchUndo.ID?
    private(set) var newSessionSwitches: Set<ServerInRepo> = []
    /// The server whose key the user wants to enter. The Servers page shows the form and sets it to nil.
    public var keyRequest: String?

    /// Messages about finished work, oldest first. They leave by themselves, except errors, which stay
    /// until the user dismisses them, tries the same thing again, or has no such problem any more.
    public internal(set) var notices: [Notice] = []
    /// The open question, or nil. The main window shows it as an alert or a dialog with its `button` and
    /// Cancel, and calls `accept(_:)` or `cancelConfirmation()`. There is never more than one.
    public internal(set) var confirmation: Confirmation?
    @ObservationIgnored var acceptedConfirmation: Confirmation.ID?
    /// Questions that came while another one was open.
    @ObservationIgnored var waitingQuestions: [Confirmation] = []
    /// The question that the window draws. It says so itself, because it needs a moment longer than `confirmation` to let one go.
    @ObservationIgnored package var drawnQuestion: Confirmation.ID? {
        didSet { askNext() }
    }
    /// Where the main window is. Set it to move inside the window. `show(_:)` also opens the window.
    /// It is never `.settings`, because the settings have their own window.
    public var route: Route {
        didSet { preferences.remember(route) }
    }
    /// The section of `route`, for the sidebar. A section opens with the item that the user looked at
    /// last in it.
    public var section: Route.Section {
        get { route.section }
        set { if newValue != route.section { route = preferences.lastPlace(in: newValue) } }
    }
    public let preferences: AppPreferences

    // MARK: - Machinery

    /// What the CLI has confirmed. The public properties are this plus the edits of `openChanges`.
    struct Facts {
        var snapshot: StatusSnapshot?
        var service: ServiceStatus?
        var cliLink: CLILinkStatus?
        /// The servers whose last switch only new sessions of the agents see.
        var newSessionSwitches: Set<ServerInRepo> = []
    }
    typealias Edit = (inout Facts) -> Void

    struct ServerInRepo: Hashable {
        let server: String
        let repo: String
    }

    @ObservationIgnored let backend: any Backend
    @ObservationIgnored let daemon: (any DaemonManaging)?
    @ObservationIgnored let host: (any AppHost)?
    @ObservationIgnored let timing: Timing

    @ObservationIgnored var confirmed = Facts()
    /// The changes that wait or run, oldest first. A switch shows its new position already, and `failure` says what is missing
    /// when the change never ends.
    @ObservationIgnored private var openChanges: [(id: Int, edit: Edit?, failure: String)] = []
    private var pending: [PendingItem: Int] = [:]
    var signIns: [String: OpenSignIn] = [:]
    @ObservationIgnored var signInTimers: [String: Task<Void, Never>] = [:]
    @ObservationIgnored var visible: Set<Surface> = []

    @ObservationIgnored private var lastID = 0
    @ObservationIgnored private var lastChange: Task<Void, Never>?
    @ObservationIgnored private var changesDone = 0
    /// The newest load of each result. `change` is the one that it still has to wait for.
    @ObservationIgnored private var loads: [AnyKeyPath: (id: Int, task: Task<Void, Never>, change: Task<Void, Never>?, hasBegun: Bool)] = [:]

    /// The last read of the state, and the one that has not begun yet.
    @ObservationIgnored private var lastRead: Task<Void, Never>?
    @ObservationIgnored private var nextRead: Task<Void, Never>?
    @ObservationIgnored private var wantsSetup = false
    @ObservationIgnored private var newestRevision: [String: UInt64] = [:]
    @ObservationIgnored private var didLookForImports = false

    /// Why the service of this app did not stay when it was started last. Nil once a service answers.
    @ObservationIgnored private(set) var whyItEnded: String?
    @ObservationIgnored private var starting: Task<Void, Never>?
    @ObservationIgnored private var listening: Task<Void, Never>?
    @ObservationIgnored private var polling: Task<Void, Never>?
    @ObservationIgnored private var debounce: Task<Void, Never>?
    @ObservationIgnored private var settling: Task<Void, Never>?
    @ObservationIgnored private var streamInstance: String?
    @ObservationIgnored private var announcedRevision: UInt64 = 0
    @ObservationIgnored private var worktreeSyncFinished = false

    /// - Parameters:
    ///   - backend: Answers the commands. The app passes a `CLIRunner`, tests and snapshots a fake.
    ///   - daemon: Starts and stops the app's own service. Without one the store only talks to the
    ///     service that already runs.
    ///   - host: Opens the window, web pages and the folder picker.
    public init(backend: any Backend, daemon: (any DaemonManaging)? = nil, host: (any AppHost)? = nil,
                preferences: AppPreferences? = nil, timing: Timing = Timing()) {
        self.backend = backend
        self.daemon = daemon
        self.host = host
        self.timing = timing
        let preferences = preferences ?? AppPreferences()
        self.preferences = preferences
        route = preferences.lastPlace(in: preferences.windowSection)
    }

    /// The store of the real app. When the CLI is missing, the store still works and `loadError` says so.
    public convenience init(daemon: any DaemonManaging, host: any AppHost) {
        let backend: any Backend
        do {
            backend = try CLIRunner()
        } catch {
            backend = UnavailableBackend(error)
        }
        self.init(backend: backend, daemon: daemon, host: host)
    }

    // MARK: - Life cycle

    /// Reads the state, starts the service if needed, and keeps the state current. Call it once at launch.
    ///
    /// The repos are there at once, also while the service still starts. The task ends when the service
    /// has answered or has failed to start. Tests and snapshots that need only one state await
    /// `refresh()` instead.
    @discardableResult
    public func start() -> Task<Void, Never> {
        if let starting { return starting }
        if daemon != nil { serviceStarts += 1 }
        tellUnfinishedChanges()
        let first = reload(includingSetup: true)
        let task = Task {
            await bringUp()
            await first.value
            guard !Task.isCancelled else { return }
            if daemon != nil { serviceStarts -= 1 }
            listen()
            await reload(includingSetup: true).value
        }
        starting = task
        return task
    }

    /// Starts the service of this app, unless one answers already.
    func bringUp(afterUninstall: Bool = false) async {
        await daemon?.ensureRunning(afterUninstall: afterUninstall)
        whyItEnded = daemon?.whyItEnded
    }

    /// Stops the listener and the timers. Call it when the app quits, after `finishChanges()`.
    /// - Parameter end: When the user began to log out or to shut the Mac down. Then the app has to go before every change is
    ///   written, and nobody reads why one did not work. The next start tells both.
    public func stop(sessionEnded end: Date? = nil) {
        for task in [starting, listening, polling, debounce, settling] { task?.cancel() }
        (starting, listening, polling, debounce, settling) = (nil, nil, nil, nil, nil)
        cancelScan()
        let failed = end.map { end in notices.filter { $0.isBadNews && $0.date >= end }.map(\.text) } ?? []
        preferences.unfinishedChanges = failed + openChanges.map { $0.failure + "." }
    }

    private func tellUnfinishedChanges() {
        let changes = preferences.unfinishedChanges
        guard !changes.isEmpty else { return }
        preferences.unfinishedChanges = []
        let isOne = changes.count == 1
        post(.error, "MCPScope had to quit during your last \(isOne ? "change" : "changes"). Check if you have to repeat \(isOne ? "it" : "them").",
             detail: changes.joined(separator: "\n"))
    }

    /// Some changes are not written yet.
    public var isChanging: Bool { !openChanges.isEmpty }

    /// Returns when all changes are written or have failed, also those that begin meanwhile.
    func changesEnd() async {
        while isChanging { await lastChange?.value }
    }

    /// Call it when the panel or a window becomes visible. The store then refreshes at once.
    public func surfaceAppeared(_ surface: Surface) {
        visible.insert(surface)
        confirmed.newSessionSwitches = []
        publish()
        reload(includingSetup: true)
    }

    /// Call it when the panel or a window goes away. A question that is still open in the main window
    /// counts as cancelled.
    public func surfaceDisappeared(_ surface: Surface) {
        visible.remove(surface)
        if surface == .window { (waitingQuestions, confirmation, drawnQuestion) = ([], nil, nil) }
    }

    /// Reads the state again because the user asked for it. `isPending(.global(.refresh))` is true
    /// meanwhile, for a small spinner in a toolbar.
    @discardableResult
    public func refresh() -> Task<Void, Never> {
        begin(.global(.refresh))
        return Task {
            await reload(includingSetup: true).value
            end(.global(.refresh))
        }
    }

    // MARK: - Questions that every view has

    /// True while a change to this item waits or runs. Show a small spinner on that one control, and
    /// disable it only when a second click makes no sense, as for Sign In.
    public func isPending(_ item: PendingItem) -> Bool {
        pending[item] != nil
    }

    /// The short answer to "is everything fine?", for the menu bar icon and the head of the panel.
    public var overall: Overall {
        if isServiceStarting { return .starting }
        // An older state can still be on the page, but nobody knows if it is still true.
        if loadError != nil { return .unreadable }
        guard let snapshot else { return .starting }
        guard snapshot.brokerReachable else { return .stopped }
        return problemCount == 0 ? .fine : .needsAttention(problemCount)
    }

    /// The connected repo with this slug.
    public func repo(_ slug: String) -> RepoRow? {
        repos.first { $0.slug == slug }
    }

    /// The catalog server with this name.
    public func server(_ name: String) -> CatalogServerRow? {
        servers.first { $0.name == name }
    }

    /// What the tool calls this server when it signs in or clears the cache: its name, because the broker ID can be the name of
    /// another server. A tool before 0.4 knows only the ID there.
    func wordForTool(_ name: String) -> String {
        snapshot?.cliVersion == nil ? server(name)?.brokerKey ?? name : name
    }

    /// The name to show for the `server` of an activity event, which is a broker ID.
    public func serverName(for event: ActivityEvent) -> String {
        servers.first { $0.brokerKey == event.server }?.name ?? event.server
    }
}

// MARK: - Types

extension AppStore {
    /// How the store learns about changes.
    public enum Connection: Equatable, Sendable {
        /// The app has just started.
        case connecting
        /// Every change arrives at once.
        case live
        /// The service does not answer. The store notices when it is back.
        case offline
        /// There is no event stream, so the store reads the state on a timer.
        case polling
    }

    public enum Overall: Equatable, Sendable {
        /// The app or the service has just started. Nothing is wrong yet.
        case starting
        case fine
        /// This many things need the user. Something that the user chose, such as a paused server, is
        /// in `attention` but does not count.
        case needsAttention(Int)
        case stopped
        /// The state cannot be read, and `loadError` says why. An older one can still be on the page.
        case unreadable
    }

    /// The pauses and life times of the store. Only tests change them.
    public struct Timing: Sendable {
        /// From the first change event to the refresh. Later events in between join it.
        public var debounce: Duration = .milliseconds(100)
        /// Between two refreshes without an event stream, while a surface is visible or not.
        public var poll: Duration = .seconds(15)
        public var hiddenPoll: Duration = .seconds(60)
        /// How long a notice stays. One with something to do, such as Undo, stays as long as `undo`. An error stays.
        public var success: Duration = .seconds(5)
        public var info: Duration = .seconds(8)
        public var warning: Duration = .seconds(20)
        public var undo: Duration = .seconds(60)
        /// How long the service can need after its start until it knows all servers.
        public var serviceStart: Duration = .seconds(10)
        /// How long the store waits for the user to finish a sign-in in the browser.
        public var signIn: Duration = .seconds(300)
        /// How long a quit waits for the last changes before the window opens and says so.
        public var quit: Duration = .seconds(1)
        public init() {}
    }
}

// MARK: - Showing facts and switches

extension AppStore {
    /// Shows what is confirmed plus the switches that still wait for the CLI.
    func publish() {
        var facts = confirmed
        for change in openChanges { change.edit?(&facts) }
        if isServiceNew { facts.snapshot?.attention.removeAll(where: \.isAboutUnknownServer) }
        if let whyItEnded { facts.snapshot?.attention.sayWhyItEnded(whyItEnded) }
        func set<T: Equatable>(_ property: ReferenceWritableKeyPath<AppStore, T>, _ value: T) {
            if self[keyPath: property] != value { self[keyPath: property] = value }
        }
        set(\.repos, facts.snapshot?.repos ?? [])
        set(\.servers, facts.snapshot?.catalog ?? [])
        set(\.attention, facts.snapshot?.attention ?? [])
        set(\.cache, facts.snapshot?.cache)
        set(\.snapshot, facts.snapshot)
        set(\.service, facts.service)
        set(\.cliLink, facts.cliLink)
        set(\.newSessionSwitches, facts.newSessionSwitches)
        forgetOldTests()
    }

    func nextID() -> Int {
        lastID += 1
        return lastID
    }

    func begin(_ item: PendingItem) {
        pending[item, default: 0] += 1
    }

    func end(_ item: PendingItem) {
        guard let count = pending[item] else { return }
        pending[item] = count > 1 ? count - 1 : nil
    }

    /// Runs one change after all changes that were asked for before it, then refreshes.
    ///
    /// `edit` shows the result at once. A failure takes it back and posts `failure` with the reason.
    /// Never await `load` or another change inside `work`: both wait for this change.
    @discardableResult
    func change(_ item: PendingItem, failure: String, edit: Edit? = nil,
                _ work: @escaping @MainActor () async throws -> Void) -> Task<Void, Never> {
        removeNotices(about: item)
        begin(item)
        let id = nextID()
        openChanges.append((id, edit, failure))
        if edit != nil { publish() }
        let previous = lastChange
        let run = Task {
            await previous?.value
            do {
                try await work()
                edit?(&confirmed)
            } catch {
                report(error, as: failure, about: item)
            }
            openChanges.removeAll { $0.id == id }
            changesDone += 1
            forgetTests(after: item)
            publish()
        }
        lastChange = run
        return Task {
            await run.value
            await reload(includingSetup: item.changesSetup).value
            end(item)
        }
    }

    /// Reads a result after the changes that were asked for before it. Two loads of the same result run
    /// in order, so the last one wins. All that are asked for before the second one begins share it.
    @discardableResult
    func load<Value>(_ target: ReferenceWritableKeyPath<AppStore, Loadable<Value>>,
                     _ work: @escaping @MainActor () async throws -> Value) -> Task<Void, Never> {
        if let next = loads[target], !next.hasBegun {
            loads[target]?.change = lastChange
            return next.task
        }
        let previous = loads[target]?.task, id = nextID()
        self[keyPath: target].isLoading = true
        let task = Task {
            await previous?.value
            while !Task.isCancelled, let change = loads[target]?.change {
                loads[target]?.change = nil
                await change.value
            }
            // Nobody wants it any more after `cancelLoad`, and the place can belong to another one by now.
            guard !Task.isCancelled else { return }
            loads[target]?.hasBegun = true
            // A pause test shares its place with the other tests and has just ended.
            if !self[keyPath: target].isLoading { self[keyPath: target].isLoading = true }
            do {
                let value = try await work()
                guard !Task.isCancelled else { return }
                self[keyPath: target].value = value
                self[keyPath: target].error = nil
            } catch {
                guard !Task.isCancelled else { return }
                self[keyPath: target].error = describe(error)
            }
            self[keyPath: target].loadedAt = Date()
            if loads[target]?.id == id { (loads[target], self[keyPath: target].isLoading) = (nil, false) }
        }
        loads[target] = (id, task, lastChange, false)
        return task
    }

    /// Ends a load at once. The next one does not wait for what it leaves behind.
    func cancelLoad<Value>(_ target: ReferenceWritableKeyPath<AppStore, Loadable<Value>>) {
        guard let load = loads.removeValue(forKey: target) else { return }
        load.task.cancel()
        self[keyPath: target].isLoading = false
    }

    /// Reads once more when a change has ended meanwhile. The first answer can be from before it.
    func settled<Value>(_ read: () async throws -> Value) async throws -> Value {
        while true {
            let changesBefore = changesDone, value = try await read()
            if changesBefore == changesDone || Task.isCancelled { return value }
        }
    }
}

// MARK: - Refreshing

extension AppStore {
    /// Reads the state now. Calls during a read share one more read after it, so the state is never
    /// older than the call. The task ends with that read, no matter how many calls come after it.
    @discardableResult
    func reload(includingSetup: Bool = false) -> Task<Void, Never> {
        wantsSetup = wantsSetup || includingSetup
        if let nextRead { return nextRead }
        let previous = lastRead
        let task = Task {
            await previous?.value
            nextRead = nil
            while await !readState() {}
        }
        (lastRead, nextRead) = (task, task)
        return task
    }

    /// False when a change has ended meanwhile. The answer can be from before it, so somebody has to ask again.
    private func readState() async -> Bool {
        let changesBefore = changesDone
        do {
            let fresh = try await readStatus()
            guard changesBefore == changesDone else { return false }
            accept(fresh)
        } catch {
            guard changesBefore == changesDone else { return false }
            loadError = describe(error)
        }
        // A hello can have stopped the timer while the command was on its way.
        if listening != nil, needsTimer, polling == nil { poll() }
        guard wantsSetup else { return true }
        // Who asks from now on wants a newer answer than this one.
        wantsSetup = false
        let link = await backend.cliLinkStatus()
        let service = daemon?.supportsLaunchAgent == true ? try? await backend.serviceStatus() : nil
        guard changesBefore == changesDone else {
            wantsSetup = true
            return false
        }
        confirmed.cliLink = link
        confirmed.service = service ?? confirmed.service
        publish()
        return true
    }

    private func readStatus() async throws -> StatusSnapshot {
        do {
            return try await backend.status()
        } catch CLIRunnerError.executionFailed where confirmed.snapshot == nil {
            // Only now: status finds the files of an old installation, and a new manifest would hide them.
            do {
                try await backend.ensureInitialized()
            } catch {
                // Another program can have made one in the meantime. Else this error says why there is none.
                guard let status = try? await backend.status() else { throw error }
                return status
            }
            return try await backend.status()
        }
    }

    private func accept(_ answer: StatusSnapshot) {
        guard !isOutdated(answer) else { return }
        let last = lastUpdated
        loadError = nil
        lastUpdated = Date()
        var fresh = answer
        if isServiceStarting, !fresh.brokerReachable {
            // The app starts or restarts the service at this moment, so no answer from it is no alarm.
            // At launch this shows the repos at once. Later it would only hide what is known.
            guard confirmed.snapshot == nil else { return }
            fresh.attention = []
        }
        let before = confirmed.snapshot?.attention ?? []
        if fresh.brokerReachable { whyItEnded = nil }
        noticeStart(of: fresh)
        forgetReplaced(in: fresh, since: last)
        confirmed.snapshot = fresh
        publish()
        let solved = before.filter { old in !fresh.attention.contains { $0.id == old.id } }
        removeErrors(aboutSolved: solved)
        // The user can also say yes in Codex itself. A click in this app reads the rest again by itself.
        readAgainAboutCodex(in: solved.compactMap(\.ignoredByCodex).filter { !isPending(.codexTrust($0)) })
        finishSignIns()
        lookForImportsOnFirstRun()
    }

    /// Another service answers now, or one that did not answer before.
    private func noticeStart(of fresh: StatusSnapshot) {
        guard fresh.brokerReachable, let before = confirmed.snapshot,
              !before.brokerReachable || before.instanceID != fresh.instanceID else { return }
        isServiceNew = true
        settling?.cancel()
        settling = Task {
            try? await Task.sleep(for: timing.serviceStart)
            guard !Task.isCancelled else { return }
            isServiceNew = false
            publish()
        }
    }

    /// Two readers can answer in the wrong order. Revisions only compare within one daemon instance.
    private func isOutdated(_ fresh: StatusSnapshot) -> Bool {
        guard let instance = fresh.instanceID, !instance.isEmpty, let revision = fresh.revision else { return false }
        if let newest = newestRevision[instance], revision < newest { return true }
        newestRevision[instance] = revision
        return false
    }

    /// A new user has no servers and no repos. Show at once what the agents already have. This only
    /// reads, and it does not touch folders that make macOS ask for permission.
    private func lookForImportsOnFirstRun() {
        guard !didLookForImports, let snapshot = confirmed.snapshot, snapshot.repos.isEmpty, snapshot.catalog.isEmpty
        else { return }
        didLookForImports = true
        if imports.value == nil { loadImports() }
    }

    private func listen() {
        connection = .connecting
        poll()
        listening = Task { [weak self, backend] in
            for await event in backend.events() { self?.handle(event) }
            guard !Task.isCancelled else { return }
            self?.setConnection(.polling)
        }
    }

    private func handle(_ event: StreamEvent) {
        switch event {
        case let .hello(daemon):
            streamInstance = daemon.instanceID
            announcedRevision = daemon.revision
            setConnection(.live)
            reload(includingSetup: true)
            loadActivity()
        case let .change(revision, _):
            if backups.value != nil { loadBackups() }
            announcedRevision = max(announcedRevision, revision)
            reloadSoon()
        case let .activity(event):
            activity.receive(event)
            // The list of worktrees can arrive before the service finishes writing their files.
            // Its completion is an activity event, sometimes with no new settings revision.
            if event.method == "worktree/sync" {
                worktreeSyncFinished = true
                reloadSoon()
            }
        case .offline:
            setConnection(.offline)
            reloadSoon()
        case .interrupted, .unsupported:
            setConnection(.polling)
        }
    }

    private func reloadSoon() {
        guard debounce == nil else { return }
        debounce = Task {
            try? await Task.sleep(for: timing.debounce)
            debounce = nil
            guard !Task.isCancelled else { return }
            if worktreeSyncFinished {
                worktreeSyncFinished = false
                reload()
                if configFiles.hasEnded && visible.contains(.window) { loadConfigFiles() }
                return
            }
            // The refresh after our own change has often read this revision already.
            let known = confirmed.snapshot
            if connection == .live, known?.instanceID == streamInstance, let revision = known?.revision,
               revision >= announcedRevision { return }
            reload()
        }
    }

    private func setConnection(_ new: Connection) {
        guard connection != new else { return }
        connection = new
        poll()
    }

    /// Reads the state on a timer, but only while nothing else tells the store about changes.
    private func poll() {
        polling?.cancel()
        polling = nil
        guard needsTimer else { return }
        polling = Task { [weak self] in
            while let pause = self.map({ $0.visible.isEmpty ? $0.timing.hiddenPoll : $0.timing.poll }) {
                try? await Task.sleep(for: pause)
                guard !Task.isCancelled, let self else { return }
                await reload(includingSetup: true).value
                guard !Task.isCancelled else { return }
                if !visible.isEmpty { loadActivity() }
                guard needsTimer else {
                    polling = nil
                    return
                }
            }
        }
    }

    /// No event of the stream says that a damaged state can be read again, or that a service answers again that only stood still
    /// for some seconds.
    private var needsTimer: Bool { connection != .live || loadError != nil || confirmed.snapshot?.brokerReachable == false }
}
