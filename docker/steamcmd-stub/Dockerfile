# Stand-in for SteamCMD in integration tests (08 §3.2). Accepts the same argv shape as the
# real steamcmd binary and writes a minimal fake install instead of downloading ~1 GB from
# Steam — mirrors docker/valheim-stub's own reason for existing (06 §4).
FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf

# Matches valheim-stub and the uid every container runs as (08 §2): a stub that installs
# as root would hide the ownership failure A4 exists to catch.
RUN addgroup -g 10000 valmin && adduser -D -u 10000 -G valmin valmin

COPY app-info.vdf /usr/local/share/app-info.vdf
# The code each build's version is read from: up to world version 42, and up to 37.
COPY --from=builds one-zero.dll pre-one-zero.dll /usr/local/share/
COPY entrypoint.sh /usr/local/bin/steamcmd
RUN chmod 0755 /usr/local/bin/steamcmd

USER valmin
ENTRYPOINT ["/usr/local/bin/steamcmd"]
