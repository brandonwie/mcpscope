import Foundation

/// The log of the service, for the moment when it does not stay.
public enum ServiceLog {
    /// Why the service has ended, as a sentence of the command line tool, which reads the log in the same way. Nil when
    /// something else stands at the end: then the service ran, and somebody stopped it.
    ///
    /// - Parameter text: What the service has written since its start. The error of an older start is no news.
    public static func whyItEnded(_ text: String) -> String? {
        let name = "mcpscope: ", text = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let last = text.split(whereSeparator: \.isNewline).last, last.hasPrefix(name) else { return nil }
        let error = last.dropFirst(name.count)
        return "It ended with this error: \(error.hasSuffix(".") ? error.dropLast() : error)."
    }
}
