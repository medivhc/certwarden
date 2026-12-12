FROM golang:1.25-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/receiver ./deploy/monitoring/receiver

FROM alpine:3.21
COPY --from=build /out/receiver /usr/local/bin/receiver
ENTRYPOINT ["receiver"]
