ARG KNK_REGISTRY_URL
ARG IMAGE_TAG
FROM ${KNK_REGISTRY_URL}/pfdebian-trixie:${IMAGE_TAG}

# The base image configures the signed PacketFence Trixie repository.
RUN apt-get -qq update \
    && apt-get -qq install -y proxysql=3.0.13+pf1 proxysql-pxc-scheduler=0.0+git1ee986f-pf1 default-mysql-client \
    && apt-get clean \
    && rm -rf /var/lib/apt/lists/*

# Keep the scheduler path used by existing ProxySQL configurations.
RUN ln -s /usr/bin/pxc_scheduler_handler /pxc_scheduler_handler

COPY bin/proxysql-read-only-handler.sh /proxysql-read-only-handler.sh
RUN chmod +x /proxysql-read-only-handler.sh
RUN mkdir -p /usr/local/pf/var/proxysql/

ENTRYPOINT ["proxysql", "-f", "-D", "/usr/local/pf/var/proxysql/", "-c", "/usr/local/pf/var/conf/proxysql.conf", "--initial", "--idle-threads"]
