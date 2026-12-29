import XCTest

/// NetworkTests works the two sample networks that test.sh runs, as somebody would. Each
/// begins with an app that was never used.
final class NetworkTests: XCTestCase {
    private let folder = URL(fileURLWithPath: ProcessInfo.processInfo.environment["TELLTALE_TEST_FILES"] ?? "")

    func testJoinAndApprove() throws {
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment["TELLTALE_TEST_FILES"] = folder.path
        app.launch()
        app.buttons["Join with this iPhone"].tap()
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

    /// Begins a vault with the code of a page, has bob administer it, and removes him.
    func testCreateAndAdminister() throws {
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment["TELLTALE_TEST_FILES"] = folder.path
        app.launch()
        app.buttons["Create a vault"].tap()
        let link = app.textFields["Or paste its link"]
        XCTAssert(link.waitForExistence(timeout: 10), app.debugDescription)
        link.tap()
        link.typeText(try String(contentsOf: folder.appendingPathComponent("link.txt"), encoding: .utf8))
        // The keyboard of a new simulator has such a button too.
        app.collectionViews.buttons["Continue"].tap()
        let you = app.textFields["You, such as alice"]
        XCTAssert(you.waitForExistence(timeout: 20), app.debugDescription)
        XCTAssert(app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS 'acme'")).firstMatch.exists, app.debugDescription)
        you.tap()
        you.typeText("alice\n")
        picture("1 review")
        let create = app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Create with'")).firstMatch
        scroll(app, to: create)
        XCTAssertFalse(create.isEnabled, "before the warning was read")
        app.switches.firstMatch.switches.firstMatch.tap()
        picture("2 warning")
        create.tap()
        let mark = app.staticTexts["mark"]
        XCTAssert(mark.waitForExistence(timeout: 60), app.debugDescription)
        try Data(mark.label.utf8).write(to: folder.appendingPathComponent("mark.txt"))
        picture("3 mark")
        app.buttons["It’s the same"].tap()

        XCTAssert(app.buttons["Devices"].waitForExistence(timeout: 20), app.debugDescription)
        app.buttons["Devices"].tap()
        XCTAssert(alone(app), app.debugDescription)
        picture("4 devices")
        press(app, "Administrators")
        press(app, "Add an administrator")
        let who = app.textFields["Who, such as bob"]
        XCTAssert(who.waitForExistence(timeout: 10), app.debugDescription)
        who.tap()
        who.typeText("bob")
        app.buttons["Make three words"].tap()
        XCTAssert(app.staticTexts["Read these to bob"].waitForExistence(timeout: 30), app.debugDescription)
        picture("5 words")
        try Data().write(to: folder.appendingPathComponent("told.txt"))
        press(app, "Yes, that was bob", within: 90)
        XCTAssert(app.staticTexts["Adds bob, who is bob."].waitForExistence(timeout: 20), app.debugDescription)
        picture("6 change")
        sign(app)

        press(app, "Remove bob", within: 30)
        XCTAssert(app.buttons["Review the change"].waitForExistence(timeout: 10), app.debugDescription)
        let named = app.descendants(matching: .any).matching(NSPredicate(format: "placeholderValue == 'Reason'")).firstMatch
        let reason = named.exists ? named : app.textViews.firstMatch
        reason.tap()
        reason.typeText("Left the team")
        app.buttons["Review the change"].tap()
        XCTAssert(app.staticTexts["Removes bob, who is bob."].waitForExistence(timeout: 20), app.debugDescription)
        sign(app)
        expectation(for: NSPredicate(format: "exists == false"), evaluatedWith: app.buttons["Remove bob"])
        waitForExpectations(timeout: 20)
        XCTAssert(alone(app), app.debugDescription)
        picture("7 alone again")

        app.terminate()
        app.launch()
        XCTAssert(app.buttons["Devices"].waitForExistence(timeout: 20), app.debugDescription)
        app.buttons["Devices"].tap()
        XCTAssert(alone(app), app.debugDescription)
    }

    private func alone(_ app: XCUIApplication) -> Bool {
        app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS 'Only one administrator'")).firstMatch.waitForExistence(timeout: 30)
    }

    private func sign(_ app: XCUIApplication) {
        let button = app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Sign with'")).firstMatch
        XCTAssert(button.waitForExistence(timeout: 10), app.debugDescription)
        button.tap()
        let counts = app.staticTexts["The change counts now"].waitForExistence(timeout: 40)
        XCTAssert(counts, app.debugDescription)
        // While the look for a face goes away, a tap can get lost.
        let done = app.buttons["Done"]
        for _ in 0..<5 where done.exists {
            done.tap()
            _ = done.waitForNonExistence(timeout: 3)
        }
        XCTAssertFalse(done.exists, app.debugDescription)
    }

    private func press(_ app: XCUIApplication, _ label: String, within seconds: Double = 20) {
        let button = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", label)).firstMatch
        XCTAssert(button.waitForExistence(timeout: seconds), app.debugDescription)
        scroll(app, to: button)
        button.tap()
    }

    private func scroll(_ app: XCUIApplication, to element: XCUIElement) {
        for _ in 0..<6 where !element.exists || !element.isHittable { app.swipeUp() }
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
