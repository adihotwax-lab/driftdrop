# How Driftdrop devices talk

There are two kinds of device:

- An **install** runs the Driftdrop program. It serves its own files from disk, finds other installs, and can host browsers.
- A **browser** is signed in to one install. It can share files too, but only while its page is open.

## Installs

**Identity.** Each install has an Ed25519 key that it keeps. Its ID is the first 16 bytes, in hex, of the SHA-256 of its public key (SubjectPublicKeyInfo).

**Discovery.** Every 5 seconds an install sends a UDP broadcast to port 47600 on each network:

```json
{"app":"driftdrop","id":"<id>","port":8080}
```

An install that hears one answers the sender directly with the same message plus `"reply":true`. Nothing in these messages is trusted. An install is listed only after a TLS connection proves its key.

**Connection.** Installs use TLS 1.3 on the same TCP port as the web page. Both sides present a self-signed certificate. The caller checks that the key matches the ID it expects, and the other side takes the caller's ID from its key. No password is involved.

Requests carry these headers. Names are URL-encoded.

| Header | Meaning |
| --- | --- |
| `Driftdrop-Name` | The name of the calling install |
| `Driftdrop-Port` | The port where it can be reached |
| `Driftdrop-For`, `Driftdrop-For-Name` | Set when it asks for one of its browsers |

A browser that comes through an install has the ID `<install>.<browser>` and needs an answer of its own.

An install can call only these:

| Request | Result |
| --- | --- |
| `GET /api/share` | Its name, and the devices there that share files. Browsers are listed only once the caller is allowed in. |
| `POST /api/access/{id}` | Asks the owner of a device for access. Use `computer` for the install itself. |
| `GET /api/files?device=&path=` | Lists a folder |
| `GET /api/file?device=&path=&view=1` | A file, with range requests. `view=1` marks it as opened rather than downloaded. |
| `GET /api/thumb?device=&path=` | A 192-pixel square JPEG |
| `GET /api/zip?device=&path=` | A folder as a zip |

Everything but the first two answers 403 until the owner allows the caller.

## The owner's page

The owner's page opens at `http://localhost:PORT/#h=KEY`. Programs can send `Authorization: Bearer KEY` instead. An app that wraps Driftdrop can choose the key with `DRIFTDROP_HOST_KEY`.

| Request | Result |
| --- | --- |
| `GET /api/hello` | `{"app","version","id","name"}`, without signing in |
| `GET /api/share` | Everything the page shows: devices, permissions, links, recent activity |
| `PUT /api/access/{id}` | `{"state":"allowed"}`, `"blocked"`, or `""` to be asked again |
| `PUT /api/device` | `{"name":"…"}` and `{"anyone":true}` |
| `POST /api/shares`, `DELETE /api/shares?name=` | Shares `{"path":"…"}` in place, or stops |
| `POST /api/peers` | Adds an install by hand: `{"address":"192.168.1.5:8080"}` |
| `GET /api/events` | A stream of server-sent events |

The stream sends `request` events with `id`, `name`, `code`, `via` and `time`, and `access` events with `id`, `name`, `via`, `kind`, `path` and `time`. `kind` is `browse`, `view`, `download` or `zip`. Opening the same file again within 10 minutes sends nothing.

These calls are refused over the internet link.

## Browsers

A browser signs in with `POST /api/login` and `{"password","name"}`, and keeps the cookie it gets. The cookie is what the owner's answer belongs to.

To share, a browser:

1. Sends its list with `PUT /api/device/files`: `{"page":"<random>","files":[{"key","path","size","modified"}]}`. The key is its own reference to the file.
2. Keeps `GET /api/device/jobs?page=` open. It returns `{"jobs":[{"id","kind","key","offset","length"}]}`. A 404 means the list must be sent again. A 409 means another page of the same device has taken over.
3. Answers each job with `POST /api/device/jobs/{id}`. For the kind `file`, the body is exactly the bytes asked for. For `thumb`, it is a small square JPEG. `DELETE` says that it can't.

The bytes pass through the install and are not stored there.
