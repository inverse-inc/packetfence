ARG KNK_REGISTRY_URL
ARG IMAGE_TAG
FROM ${KNK_REGISTRY_URL}/pfdebian:${IMAGE_TAG}

WORKDIR /usr/local/pf/

RUN mkdir -p /usr/local/pf/var/control/ && \
  mkdir -p /usr/local/pf/var/run/

COPY sbin/pfconfig-go sbin/pfconfig-go

ENTRYPOINT ["/usr/local/pf/sbin/pfconfig-go"]
