import MCPScopeCore

extension [String] {
    /// "notion, linear and sentry". English in every region, like the text around it.
    var inWords: String {
        count < 2 ? joined() : dropLast().joined(separator: ", ") + " and " + self[count - 1]
    }
}

extension String {
    /// The first letter as at the start of a sentence.
    var withCapital: String { prefix(1).uppercased() + dropFirst() }

    /// The tool writes many reasons as a part of a sentence. On a line of its own such a reason is one.
    var asSentence: String { isEmpty || hasSuffix(".") ? withCapital : withCapital + "." }

    /// The command line tool writes a name or a command between backticks, as it is usual in a terminal.
    var withoutBackticks: String {
        contains("`") ? replacing(#/`([^`]+)`/#) { "\u{201C}\($0.1)\u{201D}" } : self
    }
}

extension ShadowConflict {
    /// What is wrong, and what helps. The app has a button or a page for a command of MCPScope, so that one stays out.
    func advice(for reason: String) -> String {
        guard let remediation, !remediation.isEmpty, !remediation.contains("mcpscope "), !reason.contains(remediation) else { return reason }
        return reason + " " + remediation
    }
}
