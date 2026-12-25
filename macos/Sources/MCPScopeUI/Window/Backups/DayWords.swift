import Foundation

/// Days in words. Dates and times keep the format that the user has chosen for the Mac.
public enum DayWords {
    /// "Today", "Yesterday", or the date. The year stands there only when it is another one.
    public static func day(_ date: Date, now: Date = Date(), calendar: Calendar = .current) -> String {
        near(date, now, calendar) ?? date.formatted(style(.wide, date, now, calendar))
    }

    /// The day and the time in a few letters, such as "Today, 09:12" and "Dec 17 at 09:12". Inside a sentence it is
    /// "today, 09:12".
    public static func short(_ date: Date, inSentence: Bool = false, now: Date = Date(), calendar: Calendar = .current) -> String {
        guard let day = near(date, now, calendar) else { return date.formatted(style(.abbreviated, date, now, calendar).hour().minute()) }
        return "\(inSentence ? day.lowercased() : day), \(time(date))"
    }

    /// Only as much as a glance needs, such as "Today, 09:12" and "Dec 17".
    public static func brief(_ date: Date, now: Date = Date(), calendar: Calendar = .current) -> String {
        if calendar.isDate(date, inSameDayAs: now) { return short(date, now: now, calendar: calendar) }
        return near(date, now, calendar) ?? date.formatted(style(.abbreviated, date, now, calendar))
    }

    public static func time(_ date: Date) -> String { date.formatted(date: .omitted, time: .shortened) }

    private static func style(_ month: Date.FormatStyle.Symbol.Month, _ date: Date, _ now: Date, _ calendar: Calendar) -> Date.FormatStyle {
        let day = Date.FormatStyle.dateTime.day().month(month)
        return calendar.isDate(date, equalTo: now, toGranularity: .year) ? day : day.year()
    }

    private static func near(_ date: Date, _ now: Date, _ calendar: Calendar) -> String? {
        if calendar.isDate(date, inSameDayAs: now) { return "Today" }
        let yesterday = calendar.date(byAdding: .day, value: -1, to: now)
        return yesterday.map { calendar.isDate(date, inSameDayAs: $0) } == true ? "Yesterday" : nil
    }
}
