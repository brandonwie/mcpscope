extension [String] {
    /// "notion, linear and sentry". English in every region, like the text around it.
    var inWords: String {
        count < 2 ? joined() : dropLast().joined(separator: ", ") + " and " + self[count - 1]
    }
}

extension String {
    /// The command line tool writes a name or a command between backticks, as it is usual in a terminal.
    var withoutBackticks: String {
        contains("`") ? replacing(#/`([^`]+)`/#) { "\u{201C}\($0.1)\u{201D}" } : self
    }
}
