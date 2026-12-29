import MCPScopeCore

/// The keys that mean something in the panel. All other keys write into the search field.
package enum PanelKey {
    case up, down, left, right, space, enter, escape
}

extension PanelModel {
    /// Every row that the arrow keys can reach, from top to bottom. A row without a switch is not one of them.
    package var rows: [PanelRow] {
        guard !isSearching else { return results.map(\.id) }
        let open = openRepo?.slug
        return repos.flatMap { repo -> [PanelRow] in
            guard repo.slug == open, repo.hasSwitches else { return [.repo(repo.slug)] }
            return [.repo(repo.slug)] + servers(of: repo).filter {
                store.hasSwitch($0, in: repo) || store.isCoveredByGlobal($0, in: repo)
            }.map { .server($0.name, repo: repo.slug) }
        }
    }

    /// The highlighted row. A button that has the keyboard shows that itself, and then no row may look the same.
    package var current: PanelRow? { isKeyboardOnButton ? nil : chosen }

    /// The row that the keys belong to. A search chooses its best result by itself. The list never does, so that
    /// Return changes nothing that the user has not chosen.
    var chosen: PanelRow? {
        let rows = rows
        if let highlight, rows.contains(highlight) { return highlight }
        return isSearching ? rows.first : nil
    }

    /// The highlighted row in words. VoiceOver stays in the search field, so the panel has to tell it where the
    /// highlight is and what a key has done.
    package var spokenHighlight: String? {
        switch current {
        case let .repo(slug)?:
            let summary = openRepo?.slug == slug ? "open" : store.repo(slug).map(store.summary)?.spoken
            return [slug, summary].compactMap { $0 }.joined(separator: ", ")
        case let .server(name, slug)?:
            let repo = store.repo(slug), server = repo?.servers.first { $0.name == name }
            let state = server.flatMap { server in repo.flatMap { store.state(of: server, in: $0) } }
            let status: String
            if let server, let repo, let globalBy = store.globalOwner(of: server, in: repo) {
                status = globalBy == name ? "Global" : "Global via \(globalBy)"
            } else {
                status = server?.enabled == true ? "on" : "off"
            }
            return [isSearching ? "\(name) in \(slug)" : name, state?.word, status]
                .compactMap { $0 }.joined(separator: ", ")
        case nil:
            return nil
        }
    }

    /// False when the key has no meaning for the panel now. Then the field or the button that has the keyboard gets it.
    ///
    /// - Parameter isRepeat: The user still holds the key down.
    package func handle(_ key: PanelKey, isRepeat: Bool = false) -> Bool {
        let isInText = !isKeyboardOnButton && !query.isEmpty
        switch key {
        case .up: return move(-1)
        case .down: return move(1)
        // In a text these keys do what they always do.
        case .left where isInText, .right where isInText, .space where isInText: return false
        // Only the arrows above go on while somebody holds them. Everything else would undo itself, or happen many times.
        case _ where isRepeat: return true
        case .escape:
            if query.isEmpty { store.host?.closePanel() } else { query = "" }
            return true
        // The button that has the keyboard gets the keys that press it.
        case _ where isKeyboardOnButton: return false
        case .left: return collapse()
        case .right: return expand()
        case .space:
            _ = press()
            return true
        case .enter: return press() || (!isSearching && pressMainButton())
        }
    }

    private func move(_ step: Int) -> Bool {
        let rows = rows
        guard let now = chosen.flatMap(rows.firstIndex) else {
            highlight = step > 0 ? rows.first : rows.last
            return !rows.isEmpty
        }
        if rows.indices.contains(now + step) {
            highlight = rows[now + step]
        } else if step < 0 {
            // Above the first row nothing is highlighted, and Return belongs to the header again.
            highlight = nil
        }
        return true
    }

    /// Opens the highlighted repository, or goes into it.
    private func expand() -> Bool {
        guard case let .repo(slug)? = chosen else { return false }
        if openRepo?.slug != slug { toggle(slug) } else if rows.contains(where: { $0.isServer(of: slug) }) { _ = move(1) }
        return true
    }

    /// Closes the repository of the highlighted row.
    private func collapse() -> Bool {
        switch chosen {
        case let .repo(slug)?:
            if openRepo?.slug == slug { toggle(slug) }
        case let .server(_, slug)?:
            toggle(slug)
            highlight = .repo(slug)
        case nil:
            return false
        }
        return true
    }

    /// Does what a click on the highlighted row does.
    private func press() -> Bool {
        switch chosen {
        case let .repo(slug)?: toggle(slug)
        case let .server(name, slug)?:
            if let repo = store.repo(slug),
               let row = repo.servers.first(where: { $0.name == name }),
               let globalBy = store.globalOwner(of: row, in: repo) {
                store.leavePanel(for: .global(globalBy))
            } else {
                store.setServer(name, in: slug, on: !isOn(name, in: slug))
            }
        case nil: return false
        }
        return true
    }

    private func pressMainButton() -> Bool {
        guard let line = lines.first?.line else { return false }
        if line.id == "global-ready" {
            store.leavePanel(for: .global())
        } else if line.id == PanelLine.noRepository {
            store.chooseFolderFromPanel()
        } else if line.button != nil, store.canFix(line) {
            store.fixFromPanel(line)
        } else {
            return false
        }
        return true
    }

    package func isOn(_ server: String, in repo: String) -> Bool {
        store.repo(repo)?.servers.first { $0.name == server }?.enabled ?? false
    }
}

private extension PanelRow {
    func isServer(of slug: String) -> Bool {
        if case .server(_, slug) = self { return true }
        return false
    }
}
