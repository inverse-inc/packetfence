ARG KNK_REGISTRY_URL
ARG IMAGE_TAG
FROM ${KNK_REGISTRY_URL}/pfdebian-trixie:${IMAGE_TAG}

WORKDIR /usr/local/pf/

COPY bin bin

RUN apt-get -qq update && \
    apt-get -yqq install python3-flask python3-pymysql python3-sdnotify python3-tz gunicorn3 python3-psutil python3-redis \
        python3-samba python3-dnspython

COPY addons/ntlm-auth-api/openssl.cnf /usr/lib/ssl/openssl.cnf

WORKDIR /usr/local/pf/bin/pyntlm_auth

ENTRYPOINT ["/usr/bin/gunicorn", "-c", "/usr/local/pf/bin/pyntlm_auth/gunicorn.conf.py"]
