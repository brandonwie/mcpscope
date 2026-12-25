extension [String] {
    /// "notion, linear and sentry". English in every region, like the text around it.
    var inWords: String {
        count < 2 ? joined() : dropLast().joined(separator: ", ") + " and " + self[count - 1]
    }
}
