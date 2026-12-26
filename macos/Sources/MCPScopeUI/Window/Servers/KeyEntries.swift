import Foundation

/// The keys that a user enters for one server. Some servers want two, each in a header of its own, and the state of a
/// server does not tell which one is missing.
public struct KeyEntries: Equatable, Sendable {
    /// The headers that MCPScope knows. Empty when the user has to name one.
    public let headers: [String]
    /// The name of the header when MCPScope does not know it.
    public var newHeader = "Authorization"
    /// The headers whose new key is saved, while another one has failed.
    public private(set) var saved: Set<String> = []
    private var texts: [String: String] = [:]

    public init(headers: [String]) { self.headers = headers }

    /// The text in the field for a header. The field of a new header has an empty name, because the user can still change it.
    public subscript(header: String) -> String {
        get { texts[header] ?? "" }
        set { texts[header] = newValue }
    }

    public var fields: [String] { headers.isEmpty ? [""] : headers }

    /// The field that gets the keyboard when the form opens.
    public var initialFocus: String? { fields.first }

    /// A quiet placeholder for a `SecureField` inside a grouped form, where empty fields have no border of their own.
    public func prompt(for field: String) -> String { saved.contains(field) ? "Saved" : "Enter key" }

    /// What the user still has to enter. An empty field beside another one keeps the key that is saved for it.
    public var missing: String? {
        if headers.isEmpty, let problem = HeaderName.problem(newHeader) { return problem }
        guard fields.allSatisfy({ key(in: $0).isEmpty }) else { return nil }
        return headers.count > 1 ? "Enter a key." : "Enter the key."
    }

    public var hint: String? { fields.lazy.compactMap { KeyHint.text(header: name(of: $0), key: key(in: $0)) }.first }

    /// The keys to save, one after the other.
    public var entered: [(header: String, key: String)] {
        fields.map { (name(of: $0), key(in: $0)) }.filter { !$0.key.isEmpty }
    }

    /// Takes a key out of its field, because it does not stay in the form after its use. Until then it does stay: nobody
    /// should have to find a key again because the service did not answer.
    public mutating func markSaved(_ entry: (header: String, key: String)) {
        saved.insert(entry.header)
        let field = headers.isEmpty ? "" : entry.header
        // The user can have typed another one meanwhile, or another name for its header.
        if key(in: field) == entry.key, name(of: field) == entry.header { texts[field] = nil }
    }

    private func name(of field: String) -> String { field.isEmpty ? newHeader.trimmingCharacters(in: .whitespaces) : field }

    private func key(in field: String) -> String { self[field].trimmingCharacters(in: .whitespacesAndNewlines) }
}

/// The name of a header that somebody has typed. The command line tool has the same rule, and answers with its own options.
enum HeaderName {
    static func problem(_ name: String) -> String? {
        let name = name.trimmingCharacters(in: .whitespaces)
        if name.isEmpty { return "Enter the name of the header." }
        guard name.wholeMatch(of: #/[A-Za-z0-9!#$%&'*+.^_`|~-]+/#) == nil else { return nil }
        return "The name of a header has letters, digits and hyphens, and no spaces."
    }
}

/// The word that people forget in front of a key. A server that wants it says only that the key is wrong.
public enum KeyHint {
    public static func text(header: String, key: String) -> String? {
        guard header.trimmingCharacters(in: .whitespaces).lowercased() == "authorization", !key.isEmpty, !key.contains(" ") else { return nil }
        return "Most servers want the word Bearer and a space before the key in this header."
    }
}
