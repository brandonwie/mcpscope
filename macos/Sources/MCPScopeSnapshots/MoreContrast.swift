import AppKit

/// Lets this process draw as if the user had switched on Increase Contrast. AppKit and SwiftUI both ask this one
/// question. A window that only asks for the high contrast appearance by its name gets the normal one.
func increaseContrast() {
    let question = #selector(getter: NSWorkspace.accessibilityDisplayShouldIncreaseContrast)
    let yes: @convention(block) (NSWorkspace) -> Bool = { _ in true }
    method_setImplementation(class_getInstanceMethod(NSWorkspace.self, question)!, imp_implementationWithBlock(yes))
}
