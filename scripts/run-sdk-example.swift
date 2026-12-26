#!/usr/bin/env swift
import Foundation

struct CommandError: Error, CustomStringConvertible {
    let description: String
}

let environment = ProcessInfo.processInfo.environment
let apiPort = environment["NEXO_API_PORT"] ?? "8080"
let tenantID = environment["NEXO_TENANT_ID"] ?? "ten_sdk_example"
let merchantID = environment["NEXO_MERCHANT_ID"] ?? "mer_sdk_example"
let baseURL = environment["NEXO_BASE_URL"] ?? "http://127.0.0.1:\(apiPort)"
let repoRoot = URL(fileURLWithPath: #filePath)
    .deletingLastPathComponent()
    .deletingLastPathComponent()
    .path

func run(_ executable: String, _ arguments: [String], cwd: String? = nil, extraEnv: [String: String] = [:]) throws -> String {
    let process = Process()
    process.executableURL = URL(fileURLWithPath: "/usr/bin/env")
    process.arguments = [executable] + arguments
    if let cwd {
        process.currentDirectoryURL = URL(fileURLWithPath: cwd)
    }
    var env = environment
    for (key, value) in extraEnv {
        env[key] = value
    }
    process.environment = env
    let pipe = Pipe()
    process.standardOutput = pipe
    process.standardError = pipe
    try process.run()
    process.waitUntilExit()
    let data = pipe.fileHandleForReading.readDataToEndOfFile()
    let output = String(decoding: data, as: UTF8.self)
    if process.terminationStatus != 0 {
        throw CommandError(description: "\(executable) \(arguments.joined(separator: " ")) failed with status \(process.terminationStatus):\n\(output)")
    }
    return output
}

func postJSON(_ url: URL, body: [String: Any]) throws -> [String: Any] {
    var request = URLRequest(url: url)
    request.httpMethod = "POST"
    request.setValue("application/json", forHTTPHeaderField: "Content-Type")
    request.httpBody = try JSONSerialization.data(withJSONObject: body)
    let semaphore = DispatchSemaphore(value: 0)
    var result: Result<[String: Any], Error>!
    URLSession.shared.dataTask(with: request) { data, response, error in
        defer { semaphore.signal() }
        if let error {
            result = .failure(error)
            return
        }
        guard let http = response as? HTTPURLResponse, let data else {
            result = .failure(CommandError(description: "no HTTP response from \(url.absoluteString)"))
            return
        }
        guard (200..<300).contains(http.statusCode) else {
            let text = String(decoding: data, as: UTF8.self)
            result = .failure(CommandError(description: "POST \(url.path) returned \(http.statusCode): \(text)"))
            return
        }
        do {
            let json = try JSONSerialization.jsonObject(with: data)
            guard let object = json as? [String: Any] else {
                result = .failure(CommandError(description: "unexpected JSON response from \(url.absoluteString)"))
                return
            }
            result = .success(object)
        } catch {
            result = .failure(error)
        }
    }.resume()
    semaphore.wait()
    return try result.get()
}

func waitForReady(baseURL: String) throws {
    let deadline = Date().addingTimeInterval(30)
    let readyURL = URL(string: "\(baseURL)/readyz")!
    while Date() < deadline {
        let semaphore = DispatchSemaphore(value: 0)
        var ready = false
        URLSession.shared.dataTask(with: readyURL) { _, response, _ in
            if let http = response as? HTTPURLResponse, http.statusCode == 200 {
                ready = true
            }
            semaphore.signal()
        }.resume()
        semaphore.wait()
        if ready {
            return
        }
        Thread.sleep(forTimeInterval: 0.25)
    }
    throw CommandError(description: "API at \(baseURL) is not ready; start the stack with docker compose up -d")
}

do {
    try waitForReady(baseURL: baseURL)

    let seedSQL = """
    INSERT INTO identity_tenants (id, name) VALUES ('\(tenantID)', '\(tenantID)') ON CONFLICT (id) DO NOTHING;
    INSERT INTO identity_merchants (id, tenant_id, name) VALUES ('\(merchantID)', '\(tenantID)', '\(merchantID)') ON CONFLICT (tenant_id, id) DO NOTHING;
    """
    _ = try run("docker", ["compose", "exec", "-T", "postgres", "psql", "-U", "nexo", "-d", "nexo", "-v", "ON_ERROR_STOP=1", "-c", seedSQL], cwd: repoRoot)

    let tokenURL = URL(string: "\(baseURL)/_dev/tokens")!
    let tokenResponse = try postJSON(tokenURL, body: [
        "tenant_id": tenantID,
        "subject": "sdk-example",
        "roles": ["admin"],
    ])
    guard let token = tokenResponse["token"] as? String, !token.isEmpty else {
        throw CommandError(description: "dev token response did not include a token")
    }

    var exampleEnv = [
        "NEXO_BASE_URL": baseURL,
        "NEXO_ACCESS_TOKEN": token,
        "NEXO_MERCHANT_ID": merchantID,
    ]
    if let reference = environment["NEXO_REFERENCE"] {
        exampleEnv["NEXO_REFERENCE"] = reference
    }
    let output = try run("npm", ["--prefix", "sdk/typescript", "run", "example:capture"], cwd: repoRoot, extraEnv: exampleEnv)
    print(output, terminator: "")
} catch {
    FileHandle.standardError.write(Data("error: \(error)\n".utf8))
    exit(1)
}
