import Foundation

/// Days in words. Dates and times keep the format that the user has chosen for the Mac.
public enum DayWords {
    /// "Today", "Yesterday", or the date. The year stands there only when it is another one.
    public static func day(_ date: Date, now: Date = Date(), calendar: Calendar = .current) -> String {
        if let near = near(date, now, calendar) { return near }
        let day = Date.FormatStyle.dateTime.day().month(.wide)
        return date.formatted(calendar.isDate(date, equalTo: now, toGranularity: .year) ? day : day.year())
    }

    /// The day and the time in a few letters, such as "Today, 09:12" and "Dec 17, 09:12". Inside a sentence it is
    /// "today, 09:12".
    public static func short(_ date: Date, inSentence: Bool = false, now: Date = Date(), calendar: Calendar = .current) -> String {
        let day = (inSentence ? near(date, now, calendar)?.lowercased() : nil) ?? shortDay(date, now, calendar)
        return "\(day), \(time(date))"
    }

    /// Only as much as a glance needs, such as "Today, 09:12" and "Dec 17".
    public static func brief(_ date: Date, now: Date = Date(), calendar: Calendar = .current) -> String {
        calendar.isDate(date, inSameDayAs: now) ? short(date, now: now, calendar: calendar) : shortDay(date, now, calendar)
    }

    public static func time(_ date: Date) -> String { date.formatted(date: .omitted, time: .shortened) }

    private static func shortDay(_ date: Date, _ now: Date, _ calendar: Calendar) -> String {
        if let near = near(date, now, calendar) { return near }
        let day = Date.FormatStyle.dateTime.day().month(.abbreviated)
        return date.formatted(calendar.isDate(date, equalTo: now, toGranularity: .year) ? day : day.year())
    }

    private static func near(_ date: Date, _ now: Date, _ calendar: Calendar) -> String? {
        if calendar.isDate(date, inSameDayAs: now) { return "Today" }
        let yesterday = calendar.date(byAdding: .day, value: -1, to: now)
        return yesterday.map { calendar.isDate(date, inSameDayAs: $0) } == true ? "Yesterday" : nil
    }
}
