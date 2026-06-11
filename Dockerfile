FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN go build -o /out/webhook-app ./cmd/app

FROM alpine:3.22
WORKDIR /app
COPY --from=build /out/webhook-app /webhook-app
EXPOSE 7000 7001
CMD ["/webhook-app"]
