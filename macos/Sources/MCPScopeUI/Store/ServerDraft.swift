import Foundation
import MCPScopeCore

/// What the user has typed into the Add Server form.
public struct ServerDraft: Equatable, Sendable {
    public enum Kind: CaseIterable, Sendable { case remote, local }

    public var kind = Kind.remote
    public var name = ""
    /// The web address of a remote server.
    public var address = ""
    /// The server wants a key in a header instead of a sign-in.
    public var usesKey = false
    public var keyHeader = "Authorization"
    public var key = ""
    /// The command of a local server, as somebody would type it into a terminal. It can start with
    /// environment values, such as `NAME=value npx …`.
    public var command = ""

    public init() {}

    /// Why this server cannot be added yet, in words for the user. Nil when it can. The CLI checks
    /// everything again.
    public func problem(names taken: [String]) -> String? {
        let name = name.trimmed
        if name.isEmpty { return "Enter a name." }
        guard name.wholeMatch(of: #/[A-Za-z0-9._-]+/#) != nil else {
            return "A name has letters, digits, dots, hyphens and underscores, and no spaces."
        }
        if name.hasPrefix(".") || name.hasPrefix("-") || name.hasPrefix("_") { return "A name starts with a letter or a digit." }
        if name.count > 64 { return "A name has 64 characters at most." }
        if taken.contains(name) { return "There is a server called \(name) already." }
        switch kind {
        case .remote:
            if address.trimmed.isEmpty { return "Enter the web address of the server." }
            guard address.contains("://") else { return "The address must start with https://." }
            guard let url = URL(string: address.trimmed), let host = url.host(), !host.isEmpty else { return "This is not a web address." }
            let isLocal = ["localhost", "127.0.0.1", "::1"].contains(host.lowercased())
            let scheme = url.scheme?.lowercased()
            guard scheme == "https" || (scheme == "http" && isLocal) else { return "The address must start with https://." }
            if usesKey, let problem = HeaderName.problem(keyHeader) { return problem }
            if usesKey, key.trimmed.isEmpty { return "Enter the key." }
        case .local:
            if command.trimmed.isEmpty { return "Enter the command that starts the server." }
            guard let words = Self.words(in: command) else { return "A quote is not closed." }
            if Self.split(words).command.isEmpty { return "Enter the command after the environment values." }
        }
        return nil
    }

    var server: NewServer {
        switch kind {
        case .remote:
            return NewServer(name: name.trimmed, address: .remote(url: address.trimmed, keyHeader: usesKey ? keyHeader.trimmed : nil),
                             key: usesKey ? key.trimmed : nil)
        case .local:
            let parts = Self.split(Self.words(in: command) ?? [])
            return NewServer(name: name.trimmed, address: .local(command: parts.command, environment: parts.environment))
        }
    }

    private static func split(_ words: [String]) -> (environment: [String: String], command: [String]) {
        var environment: [String: String] = [:], rest = words[...]
        while let match = rest.first?.wholeMatch(of: #/([A-Za-z_][A-Za-z0-9_]*)=(.*)/#.dotMatchesNewlines()) {
            environment[String(match.1)] = String(match.2)
            rest = rest.dropFirst()
        }
        return (environment, Array(rest))
    }

    /// Splits a command line at spaces, with quotes and backslashes as in a shell. No shell ever runs it,
    /// so a pipe or a variable is plain text. Nil while a quote is open.
    static func words(in line: String) -> [String]? {
        var words: [String] = [], word: String?, quote: Character?
        var characters = line.makeIterator()
        while let c = characters.next() {
            if let open = quote {
                if c == open {
                    quote = nil
                } else if c == "\\", open == "\"", let next = characters.next() {
                    word = (word ?? "") + (["\"", "\\", "$", "`"].contains(next) ? "" : "\\") + String(next)
                } else {
                    word = (word ?? "") + String(c)
                }
            } else if c == "\"" || c == "'" {
                quote = c
                word = word ?? ""
            } else if c == "\\" {
                if let next = characters.next() { word = (word ?? "") + String(next) }
            } else if c.isWhitespace {
                if let done = word { words.append(done) }
                word = nil
            } else {
                word = (word ?? "") + String(c)
            }
        }
        if let word { words.append(word) }
        return quote == nil ? words : nil
    }
}

private extension String {
    var trimmed: String { trimmingCharacters(in: .whitespacesAndNewlines) }
}
