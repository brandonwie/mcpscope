/// One thing that is wrong, in the words of the command line tool.
struct Trouble: Equatable {
    enum Kind: String, CaseIterable {
        case signedOut = "signed-out", keyMissing = "key-missing", keyRejected = "key-rejected", notLoaded = "not-loaded",
             notWorking = "not-working", missingFolder = "missing-repository", outdated, unasked
    }

    let kind: Kind
    /// The server or the repository. The words must also fit with the longest names.
    var name = "google-analytics-reporting"

    /// What the status says about the account of the server.
    var signIn: String? {
        switch kind {
        case .signedOut: return "sign_in_required"
        case .keyMissing: return "header_missing"
        default: return nil
        }
    }

    var item: [String: Any] {
        func item(_ code: String, _ title: String, _ detail: String, _ more: [String: Any] = [:]) -> [String: Any] {
            ["code": code, "severity": "warning", "title": title, "detail": detail, "command": "mcpscope status"].merging(more) { $1 }
        }
        switch kind {
        case .signedOut:
            return item("sign_in_required", "\(name) is signed out", "Agents cannot use it until you sign in.", ["server": name, "action": "sign_in"])
        case .keyMissing:
            return item("header_missing", "\(name) needs its API key", "Agents cannot use it until you enter the key.", ["server": name, "action": "set_header"])
        case .keyRejected:
            return item("server_error", "\(name) does not accept the saved API key", "The last request got the answer 401.", ["server": name, "action": "set_header"])
        case .notLoaded:
            return item("server_error", "The service has not loaded \(name)", "It knows the server after a restart.", ["server": name, "action": "restart_service"])
        case .notWorking:
            return item("server_error", "The last request to \(name) failed", "It did not respond in 30 seconds, so agents in api-server, "
                + "customer-support-dashboard-next and web-app may not be able to use it.", ["server": name])
        case .missingFolder:
            return item("repo_missing", "The folder of \(name) is missing", "~/dev/\(name) was moved or deleted, so MCPScope cannot update it.",
                        ["repo": name, "action": "remove_repo"])
        case .outdated:
            return item("service_outdated", "The service runs a different version of MCPScope", "It runs 0.3.2, not 0.4.0, so some features may not work until it restarts.",
                        ["action": "restart_service"])
        case .unasked:
            return item("service_offline", "The MCPScope service cannot be asked from here", "The system blocks the connection, as it does in a sandbox, "
                + "so only a normal terminal can show the state of the servers.")
        }
    }
}
