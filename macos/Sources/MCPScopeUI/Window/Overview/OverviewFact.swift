import MCPScopeCore

/// One of the five facts below the answer of the Overview. Each opens the page that knows more.
public struct OverviewFact: Identifiable, Equatable, Sendable {
    public enum Kind: Sendable {
        case service, signIns, configFiles, commandLineTool, lastBackup

        public var title: String {
            switch self {
            case .service: return "Service"
            case .signIns: return "Sign-ins"
            case .configFiles: return "Config Files"
            case .commandLineTool: return "Command Line Tool"
            case .lastBackup: return "Last Backup"
            }
        }
    }

    public var id: Kind { kind }
    public let kind: Kind
    public let value: String
    /// Nil while the fact is fine: then the words are enough.
    public var glyph: StateGlyph?
    /// Where a click leads.
    public let place: Route
    /// What the page behind it is good for.
    public let help: String
}

extension AppStore {
    /// There is no repository yet. Damaged settings have none either, but then the answer says what to do.
    public var isFirstStart: Bool {
        snapshot != nil && repos.isEmpty && !attention.contains { $0.code == "settings_damaged" }
    }

    public var overviewFacts: [OverviewFact] { [serviceFact, signInFact, configFilesFact, commandLineToolFact, lastBackupFact] }

    private var serviceFact: OverviewFact {
        let value: String, glyph: StateGlyph?
        switch overall {
        case .starting: (value, glyph) = ("Starting…", nil)
        // The answer above says that the state is old.
        case _ where loadError != nil: (value, glyph) = ("Not known", nil)
        // A service that hangs still runs, and the answer above does not call it stopped either.
        case .stopped: (value, glyph) = (attention.contains { $0.action == .restartService } ? "No answer" : "Stopped", .critical)
        case .fine, .needsAttention: (value, glyph) = snapshot?.daemonOutdated == true ? ("Needs a restart", .problem) : ("Running", nil)
        }
        return OverviewFact(kind: .service, value: value, glyph: glyph, place: .health, help: "Open Health")
    }

    /// Counts the servers that agents use now and that need an account or a key. A paused server is a choice,
    /// and nobody can tell if it is signed in.
    private var signInFact: OverviewFact {
        guard loadError == nil else {
            return OverviewFact(kind: .signIns, value: "Not known", place: .servers(), help: "Open Servers")
        }
        let needed = servers.filter { isInUse($0) && !$0.isPaused && $0.isRemote && $0.isDaemonProxied }
        // A key can be there although the server does not accept it. Only the answer above knows that.
        let refused = attention.filter { [.signIn, .setHeader].contains($0.action) }.compactMap(\.server)
        let broken = needed.filter { [.required, .secretMissing].contains($0.signIn) || refused.contains($0.name) }
        let valid = needed.filter { [.signedIn, .secretStored].contains($0.signIn) && !refused.contains($0.name) }.count
        // Without the service nobody knows. Shortly after its start it knows only some of them.
        let known = valid + broken.count
        let value = needed.isEmpty ? "None needed" : known == 0 ? "Not known" : "\(valid) of \(known) valid"
        return OverviewFact(kind: .signIns, value: value, glyph: broken.isEmpty ? nil : .problem,
                            place: .servers(broken.count == 1 ? broken[0].name : nil),
                            help: broken.count == 1 ? "Open \(broken[0].name)" : "Open Servers")
    }

    /// True when agents get the server from MCPScope. In a read-only repository they have their own settings, and in a
    /// missing folder there are none. The status counts in the same way, so the facts never contradict the answer.
    func isInUse(_ server: CatalogServerRow) -> Bool {
        server.usedBy.compactMap(repo).contains { !$0.isReadOnly && !$0.isMissing }
    }

    private var configFilesFact: OverviewFact {
        let value: String, isFine: Bool
        if let files = configFiles.value?.files, configFiles.error == nil {
            let old = files.filter { $0.state == .outOfDate }.count
            // MCPScope does not write over these, so a person has to look at them.
            let left = files.filter(\.isLeftAlone).count
            isFine = old + left == 0
            if old > 0 {
                value = "\(old) out of date"
            } else if left > 0 {
                value = "\(left) to review"
            } else {
                value = files.isEmpty ? "None yet" : "Up to date"
            }
        } else {
            (value, isFine) = (configFiles.error == nil ? "Checking…" : "Not checked", true)
        }
        return OverviewFact(kind: .configFiles, value: value, glyph: isFine ? nil : .problem, place: .health, help: "Open Health")
    }

    private var commandLineToolFact: OverviewFact {
        let value: String
        switch cliLink {
        case nil: value = "Checking…"
        case let link?: value = link.installed ? "Installed" : "Not installed"
        }
        return OverviewFact(kind: .commandLineTool, value: value, place: .settings, help: "Open Settings")
    }

    private var lastBackupFact: OverviewFact {
        guard let all = backups.value, backups.error == nil else {
            return OverviewFact(kind: .lastBackup, value: backups.error == nil ? "Checking…" : "Not known", place: .backups(), help: "Open Backups")
        }
        // Nobody needs the backup of a change that failed.
        let last = all.first { $0.date != nil && $0.outcome == .finished }
        return OverviewFact(kind: .lastBackup, value: last?.date.map { DayWords.brief($0) } ?? "None yet", place: .backups(last?.id),
                            help: "Open Backups")
    }
}
