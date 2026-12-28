### Security

- **The master key can no longer be changed over the network.** `POST /api/vault/rotate` is gone. Use `9router-go rotate-key` on the server.
- **No request can start a program.** Tunnels, headroom, agy, opencode, video frames, browser sign-in and dashboard updates stay off until the service names their programs in `ALLOW_PROGRAMS`.
- **The password alone no longer hands over the gateway.** Sending stored keys to another address, changing who may sign in, publishing a tunnel or restoring a backup from elsewhere also needs `9router-go allow-web-changes` on the server.
- **Every change asks for the password** unless its route is listed as harmless, including the headroom routes, which a session alone could use before.

### Added

- **Audit log tab on the Security page** with search, result filter and a tamper check. Refused attempts are recorded too.
