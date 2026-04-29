# --- build ---
FROM golang:1.24-alpine AS build
WORKDIR /src
COPY . .
# go.sum may be absent if the module hasn't been tidied yet; let the build
# resolve and pin deps in one shot. Once you've run `go mod tidy` locally and
# committed go.sum, this still works (tidy is a no-op).
RUN go mod tidy
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/hookcast ./cmd/hookcast

# --- runtime ---
FROM gcr.io/distroless/static-debian12
WORKDIR /app
COPY --from=build /out/hookcast /app/hookcast
EXPOSE 8080
ENV ADDR=:8080 DATA_DIR=/data BUFFER_SIZE=25
VOLUME ["/data"]
ENTRYPOINT ["/app/hookcast"]
