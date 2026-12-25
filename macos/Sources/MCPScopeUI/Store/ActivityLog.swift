import Foundation
import MCPScopeCore
import Observation

/// The requests that agents sent through MCPScope, live.
///
/// It is separate from `AppStore`, because it can change many times per second. Only views that read
/// it here redraw. `AppStore` fills it: from the event stream, and with `AppStore.loadActivity()`.
@MainActor
@Observable
public final class ActivityLog {
    /// The newest requests first, at most `limit`.
    public private(set) var events: [ActivityEvent] = []
    /// The recent requests load. Show a spinner only while `events` is empty.
    public internal(set) var isLoading = false
    /// Why the recent requests could not be read. Live requests still arrive.
    public internal(set) var error: String?
    /// The recent requests were there once. Before that an empty list says nothing.
    public internal(set) var hasLoaded = false
    public static let limit = 500

    @ObservationIgnored private var waiting: [ActivityEvent] = []
    @ObservationIgnored private var flush: Task<Void, Never>?

    /// Adds one live request. A burst reaches the views as one update.
    func receive(_ event: ActivityEvent) {
        waiting.append(event)
        guard flush == nil else { return }
        flush = Task {
            try? await Task.sleep(for: .milliseconds(200))
            flush = nil
            merge(waiting)
            waiting = []
        }
    }

    /// Adds requests that may already be in the list. The stream and the recent list overlap.
    func merge(_ more: [ActivityEvent]) {
        var known = Set(events.map(\.id))
        let new = more.filter { known.insert($0.id).inserted }
        guard !new.isEmpty else { return }
        events = Array((new.reversed() + events).sorted { $0.time > $1.time }.prefix(Self.limit))
    }
}

extension AppStore {
    /// Reads the requests that the service still remembers. The store does this by itself each time it
    /// connects, so call it only to try again after `activity.error`.
    @discardableResult
    public func loadActivity() -> Task<Void, Never> {
        activity.isLoading = true
        return Task {
            do {
                activity.merge(try await backend.activity())
                (activity.error, activity.hasLoaded) = (nil, true)
            } catch {
                activity.error = describe(error)
            }
            activity.isLoading = false
        }
    }
}
