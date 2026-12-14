FROM buildpack-deps:bullseye-curl as builder
ARG CLIENT_VERSION


# OpenShift installer, CLI, and Cloud Credential Operator utility (ccoctl) to provision OCP clusters.
# The rhel9 ccoctl build matches the ubi9 runtime image below: update both together.
# Falls back to the un-suffixed ccoctl build for releases that do not publish a rhel9 one.
RUN OCP_MAJOR="${CLIENT_VERSION%%.*}" && \
    BASE_URL="https://mirror.openshift.com/pub/openshift-v${OCP_MAJOR}/clients/ocp/${CLIENT_VERSION}" && \
    curl -fsSLO ${BASE_URL}/openshift-install-linux-${CLIENT_VERSION}.tar.gz && \
    tar -zxf openshift-install-linux-${CLIENT_VERSION}.tar.gz openshift-install && \
    mv openshift-install /usr/local/bin/openshift-install && \
    rm openshift-install-linux-${CLIENT_VERSION}.tar.gz && \
    curl -fsSLO ${BASE_URL}/openshift-client-linux-${CLIENT_VERSION}.tar.gz && \
    tar -zxf openshift-client-linux-${CLIENT_VERSION}.tar.gz oc && \
    mv oc /usr/local/bin/oc && \
    rm openshift-client-linux-${CLIENT_VERSION}.tar.gz && \
    (curl -fsSL ${BASE_URL}/ccoctl-linux-rhel9-${CLIENT_VERSION}.tar.gz -o ccoctl.tar.gz || \
     curl -fsSL ${BASE_URL}/ccoctl-linux-${CLIENT_VERSION}.tar.gz -o ccoctl.tar.gz) && \
    tar -zxf ccoctl.tar.gz ccoctl && \
    mv ccoctl /usr/local/bin/ccoctl && \
    rm ccoctl.tar.gz

FROM registry.access.redhat.com/ubi9/ubi-minimal:9.9-1796160797
COPY --from=builder /usr/local/bin/openshift-install .
COPY --from=builder /usr/local/bin/oc .
COPY --from=builder /usr/local/bin/ccoctl .
