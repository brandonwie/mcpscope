import AppKit

/// Two copies can start together. Only the first one should show an icon and look after the service.
package struct AppLaunch {
    let pid: pid_t
    let date: Date?

    package init(pid: pid_t, date: Date?) {
        self.pid = pid
        self.date = date
    }

    package func precedes(_ other: Self) -> Bool {
        (date ?? .distantPast, pid) < (other.date ?? .distantPast, other.pid)
    }

    /// Address this process, not the bundle. Both copies have the same bundle identifier.
    package func request(link: URL?, background: Bool) -> NSAppleEventDescriptor? {
        let link = link.flatMap { Route(link: $0) == nil ? nil : $0 }
        guard link != nil || !background else { return nil }
        let event = NSAppleEventDescriptor(
            eventClass: AEEventClass(link == nil ? kCoreEventClass : kInternetEventClass),
            eventID: AEEventID(link == nil ? kAEReopenApplication : kAEGetURL),
            targetDescriptor: NSAppleEventDescriptor(processIdentifier: pid),
            returnID: AEReturnID(kAutoGenerateReturnID), transactionID: AETransactionID(kAnyTransactionID)
        )
        if let link { event.setParam(NSAppleEventDescriptor(string: link.absoluteString), forKeyword: AEKeyword(keyDirectObject)) }
        return event
    }
}
