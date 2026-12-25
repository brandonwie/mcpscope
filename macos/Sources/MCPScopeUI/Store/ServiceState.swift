import MCPScopeCore

/// What the service does now. The menu bar icon, the panel, the sidebar, the pages and the settings take their words from
/// here, so that all of them say the same as the command line tool.
public enum ServiceState: CaseIterable, Sendable {
    /// The app has just started and has no answer yet.
    case reading
    case starting
    case running
    /// It runs another version of MCPScope, and a restart helps.
    case needsRestart
    case notRunning
    /// It is there, but it hangs.
    case notAnswering
    /// It has ended with an error, or the user must repair something first.
    case cannotStart
    /// Nobody can tell. The service may well run.
    case unknown

    /// A sentence without its full stop.
    public var title: String { words.title }
    /// For a line of its own that has little room.
    public var label: String { words.label }
    /// Beside or below the word "Service".
    public var fact: String { words.fact }

    private var words: (title: String, label: String, fact: String) {
        switch self {
        case .reading: return ("MCPScope still reads its state", "Reading the state…", "Checking…")
        case .starting: return ("The service is starting", "Starting the service…", "Starting…")
        case .running: return ("The service is running", "Service running", "Running")
        case .needsRestart: return ("The service needs a restart", "Service needs a restart", "Needs a restart")
        case .notRunning: return ("The service is not running", "Service not running", "Not running")
        case .notAnswering: return ("The service does not answer", "Service does not answer", "No answer")
        case .cannotStart: return ("The service cannot start", "Service cannot start", "Cannot start")
        case .unknown: return ("MCPScope cannot read its state", "State unknown", "Not known")
        }
    }

    public var glyph: StateGlyph {
        switch self {
        case .reading, .starting: return .working
        case .running: return .fine
        case .needsRestart, .unknown: return .problem
        case .notRunning, .notAnswering, .cannotStart: return .critical
        }
    }
}

extension AppStore {
    public var serviceState: ServiceState {
        if isServiceStarting { return .starting }
        // The service can still run, but an older state does not prove that.
        guard loadError == nil else { return .unknown }
        guard let snapshot else { return .reading }
        // The status does not advise a restart while something would keep the service from starting again.
        guard !snapshot.brokerReachable else { return attention.contains { $0.code == "service_outdated" } ? .needsRestart : .running }
        guard startObstacle == nil, !hasLegacyHome else { return .cannotStart }
        return attention.lazy.compactMap(\.serviceState).first ?? .notRunning
    }
}

extension [AttentionItem] {
    /// The command line tool does not know why a service of the app has ended, and only says that it does not run. This says
    /// it with the words that the tool has for a service of launchd.
    mutating func sayWhyItEnded(_ reason: String) {
        guard let index = firstIndex(where: { $0.serviceState == .notRunning }) else { return }
        let item = self[index]
        self[index] = AttentionItem(code: item.code, severity: item.severity, title: "The MCPScope service cannot start",
                                    detail: reason, action: item.action, command: item.command)
    }
}

extension AttentionItem {
    /// The title for the panel and the windows. The tool says "The MCPScope service", because a terminal is not only about
    /// MCPScope. In the app it is "the service" everywhere.
    var heading: String {
        switch code {
        case "old_data": return "Your data must move once"
        case "service_outdated": return ServiceState.needsRestart.title
        default: return title.withoutBackticks.replacingOccurrences(of: "The MCPScope service", with: "The service")
        }
    }

    /// What belongs below the heading in the windows.
    var explanation: String {
        code == "old_data" ? "Then the service can start. Your sign-ins and keys move with your settings." : detail.withoutBackticks
    }

    /// What this says about a service that nobody can reach. Nil when it is about something else.
    var serviceState: ServiceState? {
        guard code == "service_offline" else { return nil }
        switch action {
        case .restartService?: return .notAnswering
        // A service that ended with an error would end again, and the tool says so.
        case .startService?: return title.hasSuffix("cannot start") ? .cannotStart : .notRunning
        // The system does not let MCPScope ask it.
        default: return .unknown
        }
    }
}
