import XCTest

/// NetworkTests joins the sample network that test.sh runs, and approves its
/// request as somebody would.
final class NetworkTests: XCTestCase {
    private let folder = URL(fileURLWithPath: ProcessInfo.processInfo.environment["TELLTALE_TEST_FILES"] ?? "")

    func testJoinAndApprove() throws {
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment["TELLTALE_TEST_FILES"] = folder.path
        app.launch()
        for (field, text) in [("Organization, such as acme", "acme"), ("This iPhone, such as alice-iphone", "alice-iphone"), ("You, such as alice", "alice")] {
            app.textFields[field].tap()
            app.textFields[field].typeText(text)
        }
        app.buttons["Make keys"].tap()
        XCTAssert(app.buttons["Send alice-iphone.json"].waitForExistence(timeout: 20), app.debugDescription)
        picture("1 keys")
        wait(for: "signed.json")
        app.buttons["Add network.yaml"].tap()
        app.buttons["Add signed.json"].tap()
        app.buttons["Join"].tap()

        XCTAssert(app.buttons["Review request"].waitForExistence(timeout: 20), app.debugDescription)
        XCTAssertFalse(app.staticTexts["Demo. Nothing here is real"].exists)
        picture("2 requests")
        app.buttons["Review request"].tap()
        let approve = app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Approve with'")).firstMatch
        XCTAssert(approve.waitForExistence(timeout: 20), app.debugDescription)
        expectation(for: NSPredicate(format: "isEnabled == true"), evaluatedWith: approve)
        waitForExpectations(timeout: 20)
        picture("3 review")
        approve.tap()
        // test.sh shows a face that matches.
        let given = app.staticTexts["Your share is given"]
        let isGiven = given.waitForExistence(timeout: 40)
        picture("4 answer")
        XCTAssert(isGiven, app.debugDescription)

        // It is still the same phone after it starts again.
        app.terminate()
        app.launch()
        XCTAssert(app.buttons["Requests"].waitForExistence(timeout: 20), app.debugDescription)
        picture("5 started again")
    }

    private func wait(for file: String) {
        let path = folder.appendingPathComponent(file).path
        expectation(for: NSPredicate { _, _ in FileManager.default.fileExists(atPath: path) }, evaluatedWith: nil)
        waitForExpectations(timeout: 60)
    }

    private func picture(_ name: String) {
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: folder.appendingPathComponent("\(name).png"))
    }
}
