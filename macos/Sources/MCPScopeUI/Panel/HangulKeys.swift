import Foundation

/// Reads Latin names that were typed while the Korean two-set keyboard was on.
package enum HangulKeys {
    // The keys of each letter, in the order of Unicode. A double consonant is a key with Shift, and a
    // compound letter is two keys.
    private static let leading = keys("r R s e E f a q Q t T d w W c z x v g")
    private static let vowels = keys("k o i O j p u P h hk ho hl y n nj np nl b m ml l")
    private static let trailing = keys("r R rt s sw sg e f fr fa fq ft fx fv fg a q qt t T d w c z x v g")
    private static let consonants = keys("r R rt s sw sg e E f fr fa fq ft fx fv fg a q Q qt t T d w W c z x v g")

    /// The text that the same keys write on a Latin keyboard. Everything that is not Hangul stays as it is.
    package static func latin(_ text: String) -> String {
        var typed = ""
        // The canonical decomposition splits a syllable into its letters. A letter that stands alone has a
        // code of its own.
        for scalar in text.decomposedStringWithCanonicalMapping.unicodeScalars {
            switch scalar.value {
            case 0x1100...0x1112: typed += leading[Int(scalar.value - 0x1100)]
            case 0x1161...0x1175: typed += vowels[Int(scalar.value - 0x1161)]
            case 0x11A8...0x11C2: typed += trailing[Int(scalar.value - 0x11A8)]
            case 0x3131...0x314E: typed += consonants[Int(scalar.value - 0x3131)]
            case 0x314F...0x3163: typed += vowels[Int(scalar.value - 0x314F)]
            default: typed.unicodeScalars.append(scalar)
            }
        }
        return typed
    }

    private static func keys(_ list: String) -> [String] { list.split(separator: " ").map(String.init) }
}
