# Runtime image for the Biztika API.
#
# The linux/amd64 binaries are compiled outside the image (see scripts/deploy-backend.sh) and
# copied into ./bin, so the production host never has to build the full Go
# dependency tree inside Docker.
FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -u 10001 -h /app biztika \
 && mkdir -p /app/bin /app/var/imports \
 && chown -R biztika:biztika /app

WORKDIR /app

COPY --chown=biztika:biztika bin/api /app/bin/api
COPY --chown=biztika:biztika bin/migrate /app/bin/migrate

USER biztika
EXPOSE 8080

ENTRYPOINT ["/app/bin/api"]
