# AndroidLibXrayLite

## Build requirements
* JDK
* Android SDK
* Go
* gomobile

## Build instructions
1. `git clone [repo] && cd AndroidLibXrayLite`
2. `gomobile init`
3. `go mod tidy -v`
4. `gomobile bind -v -androidapi 24 -trimpath -ldflags='-s -w -buildid= -checklinkname=0' ./`

## Pinned Xray patch build

`scripts/build-libv2ray-arm64.sh` checks out `autorepobot/xray-core` at the
commit pinned by `go.mod`, applies the HTTP CONNECT Host and private SOCKS
patches, runs their tests, and writes the arm64 AAR to
`../V2rayNG/app/libs/libv2ray.aar`.

The patch lets HTTP outbound `settings.headers.Host` control the HTTP/1.1
CONNECT `Host` line while preserving the actual tunnel target in the CONNECT
request line. HTTP/2 has only a `:authority` tunnel target, so a custom Host
header is rejected for an HTTP/2 connection rather than silently changing the
tunnel destination.

The private SOCKS patch accepts `cmccProtocol: "0x80"` or `"0x82"` on a
SOCKS outbound user. It performs the private HMAC handshake and XORs only
client-to-server bytes. TCP CONNECT is supported; UDP ASSOCIATE is rejected
explicitly because its data path has not been validated.

The bundled Android assets include `geoip.dat`, `geosite.dat`, and
`geoip-only-cn-private.dat`. The app copies any missing file to its user asset
directory on first launch, so CN/private routing works without a manual asset
download.
