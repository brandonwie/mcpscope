import Foundation

extension KeyedDecodingContainer {
    /// Go writes an empty list as null, and an older CLI leaves out the lists it does not know.
    /// Both mean "nothing here", so every list of the models in this module accepts them.
    func decode<T: Decodable>(_ type: [T].Type, forKey key: Key) throws -> [T] {
        try decodeIfPresent(type, forKey: key) ?? []
    }
}

extension Date {
    /// Reads a time that Go wrote. Go's zero time means "not set" and gives nil.
    public init?(goTimestamp text: String) {
        let withFraction = Date.ISO8601FormatStyle(includingFractionalSeconds: true)
        guard !text.hasPrefix("0001-"),
              let date = (try? withFraction.parse(text)) ?? (try? Date.ISO8601FormatStyle().parse(text)) else {
            return nil
        }
        self = date
    }
}

extension DecodingError {
    /// Names the field, because the localized text of a decoding error only says that the format is wrong.
    var fieldDescription: String {
        func path(_ context: Context, _ key: CodingKey? = nil) -> String {
            (context.codingPath + [key].compactMap { $0 }).map(\.stringValue).joined(separator: ".")
        }
        switch self {
        case let .keyNotFound(key, context): return "\(path(context, key)) is missing"
        case let .typeMismatch(_, context), let .valueNotFound(_, context): return "\(path(context)) has the wrong type"
        case let .dataCorrupted(context):
            let field = path(context)
            return field.isEmpty ? "the output is not JSON" : "\(field) is not valid"
        @unknown default: return localizedDescription
        }
    }
}
