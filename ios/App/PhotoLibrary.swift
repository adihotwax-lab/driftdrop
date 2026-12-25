import Foundation
import ImageIO
import Photos
import UIKit
import UniformTypeIdentifiers

/// Offers the photo library to the Go program as folders, one for each month.
///
/// iPhones store photos as HEIC, which many other devices can't open, so those go out as JPEG.
final class PhotoLibrary: NSObject, PHPhotoLibraryChangeObserver {
    static let shared = PhotoLibrary()
    static let path = "/driftdrop-photos" // stands for the library; nothing is there on disk

    private struct Item: Encodable {
        let name: String
        let dir: Bool
        let size: Int64
        let modified: String
    }

    private let lock = NSLock()
    private var months: [String: [PHAsset]]?
    private var names: [String: [String: PHAsset]] = [:]
    private let dates = ISO8601DateFormatter()

    static var allowed: Bool {
        let s = PHPhotoLibrary.authorizationStatus(for: .readWrite)
        return s == .authorized || s == .limited
    }

    private var watching = false

    func photoLibraryDidChange(_ change: PHChange) {
        lock.lock()
        defer { lock.unlock() }
        months = nil
        names = [:]
    }

    func list(_ dir: String) -> Data? {
        lock.lock()
        defer { lock.unlock() }
        guard Self.allowed else { return dir == "." ? Data("[]".utf8) : nil }
        let items: [Item]
        if dir == "." {
            items = byMonth().map { month, assets in
                Item(name: month, dir: true, size: 0, modified: dates.string(from: assets.last?.creationDate ?? .distantPast))
            }
        } else {
            guard let files = files(in: dir) else { return nil }
            items = files.map { name, asset in
                Item(name: name, dir: false, size: Self.size(of: asset), modified: dates.string(from: asset.creationDate ?? .distantPast))
            }
        }
        return try? JSONEncoder().encode(items)
    }

    // The rest of this section is called with the lock held.

    private func byMonth() -> [String: [PHAsset]] {
        if let months { return months }
        if !watching { // not sooner, because iOS asks for access when this is called without it
            watching = true
            PHPhotoLibrary.shared().register(self)
        }
        let options = PHFetchOptions()
        options.sortDescriptors = [NSSortDescriptor(key: "creationDate", ascending: true)]
        let month = DateFormatter()
        month.locale = Locale(identifier: "en_US_POSIX")
        month.dateFormat = "yyyy-MM"
        var out: [String: [PHAsset]] = [:]
        PHAsset.fetchAssets(with: options).enumerateObjects { asset, _, _ in
            guard asset.mediaType == .image || asset.mediaType == .video else { return }
            out[asset.creationDate.map(month.string) ?? "Undated", default: []].append(asset)
        }
        months = out
        return out
    }

    private func files(in month: String) -> [String: PHAsset]? {
        if let known = names[month] { return known }
        guard let assets = byMonth()[month] else { return nil }
        var out: [String: PHAsset] = [:]
        for asset in assets {
            guard let r = Self.resource(asset) else { continue }
            let original = PHAssetResource.assetResources(for: asset).first?.originalFilename ?? r.originalFilename
            let stem = ((original as NSString).deletingPathExtension).replacingOccurrences(of: "/", with: "_")
            var ext = (r.originalFilename as NSString).pathExtension.lowercased()
            if asset.mediaType == .image, !["jpg", "jpeg", "png", "gif", "webp"].contains(ext) { ext = "jpg" }
            var name = "\(stem.isEmpty ? "photo" : stem).\(ext)"
            var n = 2
            while out[name] != nil { // cameras start counting again after 9999
                name = "\(stem) (\(n)).\(ext)"
                n += 1
            }
            out[name] = asset
        }
        names[month] = out
        return out
    }

    private func asset(_ path: String) -> (PHAsset, String)? {
        let parts = path.split(separator: "/").map(String.init)
        guard Self.allowed, parts.count == 2 else { return nil }
        lock.lock()
        defer { lock.unlock() }
        return files(in: parts[0])?[parts[1]].map { ($0, parts[1]) }
    }

    /// The version with the owner's edits, or else the original.
    private static func resource(_ asset: PHAsset) -> PHAssetResource? {
        let all = PHAssetResource.assetResources(for: asset)
        let wanted: [PHAssetResourceType] = asset.mediaType == .video ? [.fullSizeVideo, .video] : [.fullSizePhoto, .photo]
        for type in wanted {
            if let r = all.first(where: { $0.type == type }) { return r }
        }
        return nil
    }

    private static func size(of asset: PHAsset) -> Int64 {
        guard let r = resource(asset), r.responds(to: Selector(("fileSize"))) else { return 0 }
        return (r.value(forKey: "fileSize") as? NSNumber)?.int64Value ?? 0
    }

    /// Writes the whole file to dest. Waits, because the Go program calls this from a thread of its own.
    func export(_ path: String, to dest: URL) -> Bool {
        guard let (asset, name) = asset(path) else { return false }
        let done = DispatchSemaphore(value: 0)
        var ok = false
        if asset.mediaType == .video {
            guard let r = Self.resource(asset) else { return false }
            try? FileManager.default.removeItem(at: dest) // it must not exist yet
            let options = PHAssetResourceRequestOptions()
            options.isNetworkAccessAllowed = true // the original may be in iCloud
            PHAssetResourceManager.default().writeData(for: r, toFile: dest, options: options) { error in
                ok = error == nil
                done.signal()
            }
        } else {
            let options = PHImageRequestOptions()
            options.isNetworkAccessAllowed = true
            options.version = .current
            options.deliveryMode = .highQualityFormat
            PHImageManager.default().requestImageDataAndOrientation(for: asset, options: options) { data, type, _, _ in
                if let data { ok = Self.write(data, type: type, as: name, to: dest) }
                done.signal()
            }
        }
        done.wait()
        return ok
    }

    /// Keeps the bytes as they are if the name already says what they are.
    private static func write(_ data: Data, type: String?, as name: String, to dest: URL) -> Bool {
        let wanted = UTType(filenameExtension: (name as NSString).pathExtension) ?? .jpeg
        if type.flatMap({ UTType($0) }) == wanted { return (try? data.write(to: dest)) != nil }
        guard let source = CGImageSourceCreateWithData(data as CFData, nil),
              let out = CGImageDestinationCreateWithURL(dest as CFURL, wanted.identifier as CFString, 1, nil) else { return false }
        // Copies the date, place and rotation along with the picture.
        CGImageDestinationAddImageFromSource(out, source, 0, [kCGImageDestinationLossyCompressionQuality: 0.92] as CFDictionary)
        return CGImageDestinationFinalize(out)
    }

    func thumb(_ path: String, to dest: URL) -> Bool {
        guard let (asset, _) = asset(path) else { return false }
        let options = PHImageRequestOptions()
        options.isNetworkAccessAllowed = true
        options.deliveryMode = .highQualityFormat // one answer, not a rough one first
        options.resizeMode = .exact
        let done = DispatchSemaphore(value: 0)
        var ok = false
        PHImageManager.default().requestImage(for: asset, targetSize: CGSize(width: 192, height: 192), contentMode: .aspectFill, options: options) { image, _ in
            if let jpeg = image?.jpegData(compressionQuality: 0.8) { ok = (try? jpeg.write(to: dest)) != nil }
            done.signal()
        }
        done.wait()
        return ok
    }
}

// What the Go program calls

let photosList: @convention(c) (UnsafePointer<CChar>?) -> UnsafeMutablePointer<CChar>? = { dir in
    guard let dir, let json = PhotoLibrary.shared.list(String(cString: dir)) else { return nil }
    return strdup(String(decoding: json, as: UTF8.self))
}

let photosExport: @convention(c) (UnsafePointer<CChar>?, UnsafePointer<CChar>?) -> Int32 = { name, dest in
    guard let name, let dest else { return 0 }
    return PhotoLibrary.shared.export(String(cString: name), to: URL(fileURLWithPath: String(cString: dest))) ? 1 : 0
}

let photosThumb: @convention(c) (UnsafePointer<CChar>?, UnsafePointer<CChar>?) -> Int32 = { name, dest in
    guard let name, let dest else { return 0 }
    return PhotoLibrary.shared.thumb(String(cString: name), to: URL(fileURLWithPath: String(cString: dest))) ? 1 : 0
}
