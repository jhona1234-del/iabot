FROM golang:alpine AS builder
WORKDIR /src
COPY go.mod ./
COPY *.go *.html ./
RUN go mod tidy && CGO_ENABLED=0 go build -ldflags="-s -w" -o iabot .

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata ffmpeg
COPY --from=builder /src/iabot /usr/bin/iabot
COPY run.sh /
RUN chmod a+x /run.sh
CMD [ "/run.sh" ]
