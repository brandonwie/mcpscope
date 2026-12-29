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

        var symbol: String {
            switch self {
            case .service: return "bolt.circle"
            case .signIns: return "person.badge.key"
            case .configFiles: return "doc.text"
            case .commandLineTool: return "terminal"
            case .lastBackup: return "clock.arrow.circlepath"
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
    /// There is no repository yet. Without its settings MCPScope knows none either, but then the answer says what to do.
    public var isFirstStart: Bool { snapshot != nil && repos.isEmpty && !servers.contains(where: \.isGlobal) && canUseSettings }

    public var overviewFacts: [OverviewFact] { [serviceFact, signInFact, configFilesFact, commandLineToolFact, lastBackupFact] }

    private var serviceFact: OverviewFact {
        let state = serviceState, needsUser = [.critical, .problem].contains(state.glyph)
        return OverviewFact(kind: .service, value: state.fact, glyph: needsUser ? state.glyph : nil, place: .health, help: "Open Health")
    }

    /// Counts the servers that agents use now and that need an account or a key. A paused server is a choice,
    /// and nobody can tell if it is signed in.
    private var signInFact: OverviewFact {
        guard loadError == nil else {
            return OverviewFact(kind: .signIns, value: "Not known", place: .servers(), help: "Open Servers")
        }
        let needed = servers.filter {
            ($0.isGlobal || !use(of: $0.name).active.isEmpty) && !$0.isPaused && $0.isRemote && $0.isDaemonProxied && $0.signIn != .notNeeded
        }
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

    private var configFilesFact: OverviewFact {
        let value: String, isFine: Bool
        let started = stillStartedFiles.count
        if let files = configFiles.value?.files, configFiles.error == nil {
            let old = files.filter { $0.state == .outOfDate }.count
            let left = files.filter(\.isLeftAlone).count
            // The service could not write some of them, for a reason that the report does not know.
            let isMissingSome = attention.contains(where: \.missesConfigFiles)
            let hasChanged = attention.contains { $0.code == "file_changed" }
            let hasOld = attention.contains { $0.code == "files_old" }
            isFine = old + left + started == 0 && !isMissingSome && !hasChanged && !hasOld
            if old > 0 {
                value = "\(old) out of date"
            } else if left + started > 0 {
                value = "\(left + started) \(ConfigFile.needLook(left + started))"
            } else if isMissingSome {
                value = "Some are missing"
            } else if hasChanged {
                value = "Some need a look"
            } else if hasOld {
                value = "Out of date"
            } else {
                value = files.isEmpty ? "None yet" : "Up to date"
            }
        } else if started > 0 {
            (value, isFine) = ("\(started) \(ConfigFile.needLook(started))", false)
        } else {
            (value, isFine) = (configFiles.error == nil ? "Checking…" : "Not checked", true)
        }
        return OverviewFact(kind: .configFiles, value: value, glyph: isFine ? nil : .problem, place: .health, help: "Open Health")
    }

    private var commandLineToolFact: OverviewFact {
        let value: String
        switch cliLink {
        case nil: value = "Checking…"
        // The settings say which copy of MCPScope the command starts.
        case let link?: value = link.installed || link.otherCopy != nil ? "Installed" : "Not installed"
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
