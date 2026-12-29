The extension center lets this instance publish extensions to other instances. Publishers send signed packages, an administrator reviews them, and approved versions go into a signed index that other instances can follow.

## Does this instance serve a center? {#status}

The bar at the top says it. If the center is off, an operator has to switch it on in the settings (center.enabled) and nothing else on the page works. If it is on but cannot publish, the operator still has to give it an index key. Administrators also see the index key that other instances must pin.

## Publishers {#publishers}

An administrator invites a publisher. The invite code is shown once; copy it then. The person joins with the code, a publisher id, a contact address (only administrators see it) and the public key from `nebula ext keygen`. An administrator verifies the publisher and each namespace the publisher claims, such as `acme.`. A publisher can also prove a namespace with a DNS record or a file on a domain they control. Keys can be added, and retired once another active key exists.

## Submit a package {#submit}

Pack and sign on your machine with `nebula ext pack DIR --key mykey.key`, then choose the `.nebulaext` and `.minisig` files. The center checks the package at once: size and file limits, manifest, signature by one of your keys, your namespace, version order, dependencies, a security scan and the changes in permissions against the last version. The result shows everything it found. Nothing is published until a reviewer approves it.

## Review queue {#review}

Administrators see submissions waiting for review. The page shows what changed since the last version first: new permissions, new hosts, server code, new dependencies. Then the scan and the comments. Approve the exact package shown (its sha256), ask for changes (the version closes; a changed package needs a new version) or reject for good. Approving does not publish: a second step, Publish, signs the version into the index. You cannot approve a submission of your own publisher account.

## Published versions {#published}

Each published extension lists its versions with their state. A publisher manages their own versions; an administrator manages all.

## Yank or revoke? {#yank-revoke}

Yank hides a version from new installs and from latest. Installed copies keep running, and unyank brings it back. Use it for a mistake. Revoke is for an unsafe version: instances that follow this center block the installed copies, and it cannot be undone. Deprecate only adds a message; the version stays installable.
