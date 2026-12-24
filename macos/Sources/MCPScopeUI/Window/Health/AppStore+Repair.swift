import AppKit
import MCPScopeCore

// What the buttons of the Health page do.
extension AppStore {
    func repair(_ finding: HealthFinding) {
        switch finding.repair {
        case let .fix(item): fix(item)
        case let .signIn(server): signIn(to: server)
        case let .enterKey(server):
            keyRequest = server
            show(.servers(server))
        case let .resume(server): setPaused(false, server: server)
        case .restartService: restartService()
        case .tellService: tellServiceAboutServers()
        case .rewriteConfigFiles: rewriteConfigFiles()
        case .moveData: askToMoveData()
        case let .review(folder):
            show(.connect)
            scan(folder: URL(fileURLWithPath: folder))
        case let .open(place): show(place)
        case let .showInFinder(path):
            NSWorkspace.shared.reveal(URL(fileURLWithPath: (path as NSString).expandingTildeInPath))
        case nil: break
        }
    }

    /// True while the repair of this finding runs. A sign-in that waits for the browser can always start again.
    func isRepairing(_ finding: HealthFinding) -> Bool {
        guard finding.glyph != .working else { return false }
        switch finding.repair {
        case let .fix(item): return isFixing(item)
        case let .signIn(server), let .enterKey(server), let .resume(server): return isPending(.server(server))
        case .restartService, .tellService: return isPending(.global(.service))
        case .rewriteConfigFiles: return isPending(.global(.configFiles))
        case .moveData: return isPending(.global(.migration))
        case .review, .open, .showInFinder, nil: return false
        }
    }

    /// The service reads its list of servers by itself. This helps when it has missed a change.
    @discardableResult
    public func tellServiceAboutServers() -> Task<Void, Never> {
        change(.global(.service), failure: "Could not tell the service about the servers") { [self] in
            _ = try await backend.syncBroker()
            post(.success, "The service knows all servers.", about: .global(.service))
            loadHealth()
        }
    }
}

extension NSWorkspace {
    /// Selects the file in the Finder. When the file is not there, its folder is the closest thing to show.
    func reveal(_ file: URL) {
        if FileManager.default.fileExists(atPath: file.path) {
            activateFileViewerSelecting([file])
        } else {
            open(file.deletingLastPathComponent())
        }
    }
}
