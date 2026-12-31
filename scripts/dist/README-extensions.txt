Nebula Extension Center pack
============================

A self-contained, signed tree of every extension that ships with Nebula. Three uses:

1. A static registry. Copy this directory to any static host (an S3 prefix, a web server) and add it to a Nebula server as a
   source of type "center" or "registry", pinning the public key in index.pub (hand the key over on a channel you already
   trust, for example the release page; the copy in this tree proves nothing about itself).
2. The offline bootstrap source of the all-in-one build. Unpack it on the server and set
     extensions.bootstrap_tree     = /path/to/this/directory
     extensions.bootstrap_key_file = /path/to/the/index.pub you pinned
   At start every extension is verified and put into the extension directory. No network is used.
3. `nebula serve --profile center` can serve it as the first-party catalog of an Extension Center (docs/EXTENSION-CENTER.md).

Verify before use
-----------------
  sh verify.sh                     checks every file against SHA256SUMS (needs only sha256sum)
  nebula ext tree verify . --index-key /path/to/index.pub --require-release
                                   the full check: index signature, every package signature and attestation, hashes.json

If the index says "label": "ci-ephemeral", the tree was signed with a throwaway key made for one build. It proves the files are
intact; it does not mean the project released them. A server pinned to the release key refuses it.

Files
-----
  index.json, index.json.minisig   signed index (serial, build label, one attestation per version)
  <id>/<version>/<id>-<version>.nebulaext (+ .minisig)   the packages and their signatures
  index.pub                        the public key that signed everything
  hashes.json, SHA256SUMS          every other file by sha256
