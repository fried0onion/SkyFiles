# cgofuse (SkyFiles patch)

Source: `github.com/winfsp/cgofuse@v1.6.0` (MIT license, see `LICENSE.txt`).

SkyFiles carries this small local patch because cgofuse's FUSE3 loader only
tries `libfuse3.so.3`. Some distributions (for example Debian 13) ship the same
libfuse3 3.x ABI under the soname `libfuse3.so.4`, which made every FUSE mount
fail with "cannot load libfuse3.so.3". The patched loader tries
`libfuse3.so.3`, then `libfuse3.so.4`, then `libfuse3.so`.

No other changes were made. Upstream: https://github.com/winfsp/cgofuse
