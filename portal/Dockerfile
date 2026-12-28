FROM golang:1.23-alpine AS builder
WORKDIR /app
COPY go.mod ./
COPY . .
RUN go mod tidy
RUN CGO_ENABLED=0 GOOS=linux go build -o /portal .

FROM alpine:3.20
WORKDIR /app
COPY --from=builder /portal /portal
EXPOSE 8098
ENTRYPOINT ["/portal"]
