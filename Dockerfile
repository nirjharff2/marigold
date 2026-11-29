FROM golang:1.27 AS build
WORKDIR /src
COPY . .
ENV CGO_ENABLED=0
RUN go build -trimpath -o /out/marigold ./cmd/marigold

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/marigold /marigold
ENTRYPOINT ["/marigold"]
