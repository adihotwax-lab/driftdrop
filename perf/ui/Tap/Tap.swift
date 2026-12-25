import XCTest
final class Tap: XCTestCase {
    func testSave() {
        let s = XCUIApplication(bundleIdentifier: "com.apple.mobilesafari")
        s.activate()
        let save = s.links["Save big.bin"]
        XCTAssert(save.waitForExistence(timeout: 20))
        s.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.45)).tap() // closes Safari's tip
        sleep(2)
        save.tap()
        sleep(3)
        print("RESULT marked as saved", s.buttons["Done big.bin"].exists)
        print("RESULT tree", s.debugDescription.split(separator: "\n").filter { $0.contains("label:") }.suffix(45).joined(separator: " | "))
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: ProcessInfo.processInfo.environment["SHOT"] ?? "/tmp/prompt.png"))
        let ok = s.buttons["Download"].firstMatch
        if ok.waitForExistence(timeout: 5) { print("RESULT prompt shown"); ok.tap() } else { print("RESULT no prompt") }
        sleep(25)
    }
}
