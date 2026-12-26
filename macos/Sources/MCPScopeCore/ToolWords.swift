import Foundation

extension String {
    /// What the command line tool says about an error, as a text of the app. The tool writes its name in front and goes on with a
    /// small letter. After a wrong use it tells how to type the command, which helps nobody in the app, and so do its options.
    ///
    /// The first word can be the name of a server or of a repository, so only words that are none get a capital letter.
    var inWordsOfApp: String {
        var text = self[...]
        // The error is the last thing that the tool says. Before that it can have told that it waits for another command.
        if let name = text.range(of: "\nmcpscope: ", options: .backwards) ?? text.range(of: "mcpscope: ", options: .anchored) { text = text[name.upperBound...] }
        if let usage = text.range(of: "\nUsage: mcpscope ") { text = text[..<usage.lowerBound] }
        let words = String(text).withoutCommands
            .replacing(#/Leave it out and name the header for it: mcpscope add \S+ <address> --key-header <header>\. MCPScope then asks for the key and encrypts it/#,
                       with: "Leave it out, and enter it as the key of a header")
            .replacing(#/^\S+ takes only the name of the header, such as X-Api-Key\. MCPScope asks for the key itself/#,
                       with: "This looks like a key in the place of the header. A header has a name such as X-Api-Key")
        let first = words.prefix { $0 != " " }
        return Self.firstWords.contains(String(first)) ? first.capitalized + words.dropFirst(first.count) : String(words)
    }

    /// Many texts of the tool end with a command for a terminal, such as "remove it first with: mcpscope remove notion". The app
    /// has a button or a page for that, and the sentence is whole without it.
    public var withoutCommands: String {
        replacing(#/ (first|again) with: mcpscope [^\n]+/#) { " \($0.1)." }
            .replacing(#/\nTo leave [^\n]+ out: mcpscope agents [^\n]+/#, with: "")
            .replacing(" List them with: mcpscope backups", with: "")
            .replacing(#/ take back the rest with: mcpscope restore \S+/#, with: " take back the rest in Backups.")
            .replacing(#/A backup has a copy: `mcpscope restore [^`]+` puts it back, or says where it is(\. To go on without it: `mcpscope backups delete [^`]+`)?/#,
                       with: "A backup has a copy")
    }

    private static let firstWords: Set<String> = [
        "a", "an", "another", "cannot", "corrupt", "could", "each", "invalid", "look", "needs", "no", "not", "nothing", "only", "refusing",
        "some", "something", "the", "there", "these", "this", "unknown", "unsupported", "your",
    ]
}
