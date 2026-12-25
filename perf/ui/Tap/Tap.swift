import XCTest
final class Tap: XCTestCase {
    func testSave() {
        let s = XCUIApplication(bundleIdentifier: "com.apple.mobilesafari")
        s.activate()
        let save = s.links["Save big.bin"]
        XCTAssert(save.waitForExistence(timeout: 20))
        save.tap()
        sleep(3)
        print("RESULT buttons", s.buttons.allElementsBoundByIndex.map(\.label).filter { !$0.isEmpty })
        add(XCTAttachment(screenshot: s.screenshot()))
        let ok = s.buttons["Download"].firstMatch
        if ok.waitForExistence(timeout: 5) { print("RESULT prompt shown"); ok.tap() } else { print("RESULT no prompt") }
        sleep(25)
    }
}
