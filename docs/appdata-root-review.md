# Configurable AppData root — cross-repository design review

## Motivation

A system may have an OS drive plus a separate internal SSD for application data. Existing applications, templates, backup definitions and Files views use `/DATA/AppData`. Phase 1 proposes choosing a physical AppData directory (for example `/media/AppData/apps`) while preserving that logical path and its existing API/template semantics. Other standard DATA directories remain independent and unchanged. Existing nonempty data and existing consumers require separate migration planning. No automatic movement, deletion or fallback to the OS drive is permitted.

## Proposed design and current draft

A versioned `/etc/casaos/data-directories.ini` policy identifies AppData's source by mount point, filesystem UUID and filesystem type. A separate protected fence and an independent systemd drop-in distinguish legacy mode from managed enrollment. Unconfigured hosts retain legacy behavior. A committed mapping requires a positively verified mount stack and current boot evidence before Docker starts. LocalStorage builds a descriptor-based read-only tmpfs guard below the compatibility bind, so loss of the upper mount cannot reveal a writable system-drive directory. The standard directory modes, including 0777, are retained. The protected policy, fence, lease and approval records have separate ownership and permission requirements.

A verified `/DATA` parent bind can expose all application and personal files. The AppManagement and UI drafts propose an explicit owner confirmation for that precise bind, generation, project, destinations and modes. This is intentionally a broad access grant. Whole-AppData binds, physical aliases, unsafe propagation and arbitrary overlapping parents are rejected. Default recursively read-only binds are treated as potentially writable without a proven recursive read-only option.

### Path replacement safety

Mode 0777 allows a writer to rename a directory or replace it with a symlink after an ordinary path check. Passing the same path string to Docker cannot guarantee that Docker resolves the checked inode. The Common draft adds an existing-source no-follow descriptor walk (`OpenLogicalBindSource`) and a non-recursive detached bind cloned directly from that descriptor (`CloneLogicalBindSource`). The isolated Linux tests replace the original directory or file with a symlink after cloning, attach the clone to a private fixture path, and verify that writes reach only the originally checked inode. Special files, existing symlinks and nested mount crossings are refused.

The detached clone is a candidate building block. The daemon-visible protected mountpoint registry, persistent logical-source accounting, recreation before Docker starts, mapping of inspect/backup/rollback paths and lifecycle-safe cleanup still need implementation and a real daemon proof. Current readiness intentionally rejects unrecognized aliases. Do not loosen that check until a durable, complete registry and positive verification protocol exists. Managed enrollment is disabled in this series (`CanActivate` remains false). No activation writer or migration is included.

## Review units

- Common — strict policy and independent enrollment evidence; mountinfo, UUID/device/inode/mount ID checks; path classification, protected records, lock, detached bind primitive and tests.
- LocalStorage — owner status/preflight, registered and live device inventory, persisted Docker configuration observation, read-only underlay, boot restore and check-only command, preliminary guards for legacy merge/setup operations.
- Core — preliminary Files path-scope and Samba share/reownership checks.
- VirtManagement — preliminary share and storage overlap protection.
- AppManagement — preliminary lifecycle checks, Compose parent consent, Git and logs, sync, relocation, backup and rollback safeguards. System settings restore in managed mode is currently refused until staged verification is designed and tested.
- Install — preliminary incompatible managed installer and uninstaller refusal.
- UI — owner confirmation for exact DATA parent binds, consent digest and narrow translations; storage enrollment UI remains outstanding.

These drafts use an external local Go workspace pointing at the feature branches. Downstream module version pins have deliberately not changed. CI in the individual downstream repos requires Common to be available through a reviewed version bump or an explicitly constructed integration workspace. Each draft is for review and may be split further. No release pins, production activation or migration.

## Evidence and recommended CI expansion

The Common focused Linux suite passed nine top-level tests, including the two new detached bind subcases (directory and regular file), the strict policy failure matrix, mount identity matrix and protected record/lease checks. The privileged cases ran inside a disposable networkless mount namespace with no host storage mounted. Common Windows-compatible parser tests and vet passed before the handoff addition. The LocalStorage mount-namespace proof and two independent synthetic Debian VM sequences passed initial boot, reboot and cold boot without the virtual ext4 SSD (six successful boot stages). The VM exercised the actual readiness checker through a transient systemd ExecStartPre, not a real Docker daemon. Core selected Files and Samba regressions, VirtManagement tests and targeted AppManagement regressions passed in isolated Linux containers. The latest AppManagement test binary and executable compiled, and seven selected tests passed (parent consent digest, backup inventory, restore refusal and rollback). UI: four Vitest suites, 36 tests passed (including the new parent confirmation tests and existing API/refresh regressions).

Full upstream test suites, race tests across downstream code, and integration tests with real Docker, actual Restic/rclone, SMB ACL and installer upgrades are still needed. The review should verify baseline failures separately. The existing Common Linux workflow runs coverage and race tests; the privileged opt-in tests require an isolated mount namespace. On a disposable Linux CI runner, after normal tests, a targeted proof can compile a test executable and invoke:

```sh
proof_dir=$(mktemp -d)
go test -c -o "$proof_dir/appdata.test" ./utils/appdata
sudo unshare --mount --propagation private env RECASAOS_ISOLATED_MOUNT_TEST=1 \
  "$proof_dir/appdata.test" -test.v
```

Use a disposable VM for the full installer and daemon checks. Never run privileged proofs on a machine with real AppData. Add cases to the existing installer VM workflow for:

1. Plain `/DATA` and mergerfs layouts; independent ext4/XFS data device; wrong/missing/delayed SSD; root-only directory masquerading as a mount; new boot, repeated boot and reattachment. Assert underlying system and merge data remain unchanged and no fallback folder is created.
2. A real daemon with startup/restart policy, socket activation, live-restore, service reset-failed and interrupted boot. Complete the protected daemon-visible bind handoff, continuously race source renames/symlink replacements and test both file and directory binds; persist/reconstruct the same generation safely before daemon start. Reject missing or unverified handoff entries and ensure no stale aliases remain.
3. Files, Samba membership and ACL/reownership, existing exports, VirtManagement, logical and physical aliases, `/DATA` parent access and direct fixed sources. Check permissions, ACLs, xattrs and witness bytes. Test denied requests with member sessions and changes to a previously approved Compose bind.
4. Existing App Store templates, imports, raw AppID variables, Git adopted/created projects, v1 container entry points, logs, sync, volume and Docker engine relocation, fixed and shared names, uninstall ownership and old stopped containers.
5. Actual Restic/rclone jobs and excluded nested paths, settings archive restore staging (policy, disk DB, Samba exports), interrupted restore, backup retention, update and rollback on distinct filesystems, full disks, shared directories and checksums; no successful status or destructive cleanup when unavailable.
6. Stable-to-candidate upgrade, mixed/incompatible bundles, installer undo, managed uninstall and crash at each durable enrollment transition. Check effective systemd configuration and optional module capability. Only after this evidence implement offline journaled first enrollment and owner storage/recovery UI; defer moving existing data to a separate transactional migration feature.

## Review decision requested

Please review the policy and mount identity boundaries first, then the descriptor handoff design, boot/consumer coverage and failure semantics. The partial integration drafts are provided for concrete review of component entry points and test gaps; they are not ready to merge as an enabled feature. The final implementation should keep small focused review units, existing coding conventions, legacy behavior, and the no-migration/no-fallback invariants.
