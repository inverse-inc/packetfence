ARG KNK_REGISTRY_URL
ARG IMAGE_TAG
ARG BUILDER_TAG
FROM ${KNK_REGISTRY_URL}/pfbuild-debian-bookworm:${BUILDER_TAG}

RUN mkdir -p /usr/local/pf/
RUN mkdir -p /usr/local/pf/var/control/ && \
  mkdir -p /usr/local/pf/var/run/

WORKDIR /usr/local/pf/

COPY go/go.mod go/
COPY go/go.sum go/

WORKDIR /usr/local/pf/go/

ENV GOPROXY=direct
RUN go mod download

WORKDIR /usr/local/pf/
COPY ./go go/
COPY ./config.mk config.mk
COPY ./Makefile Makefile

WORKDIR /usr/local/pf/go/

ARG GO_CHECK=no
RUN if [ "$GO_CHECK" = "yes" ]; then make check; fi
RUN "make pfconfig-go"

FROM ${KNK_REGISTRY_URL}/pfdebian:${IMAGE_TAG}
WORKDIR /usr/local/pf/
COPY --from=0 /usr/local/pf/go/pfconfig-go ./sbin/pfconfig-go
ENTRYPOINT ["sbin/pfconfig-go"]
