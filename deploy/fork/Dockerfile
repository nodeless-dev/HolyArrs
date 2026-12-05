FROM scratch
ARG TARGETARCH
ADD rootfs-${TARGETARCH}.tar.gz /
COPY LICENSE /LICENSE
LABEL org.opencontainers.image.title="HolyArrs Compatibility Fork" \
      org.opencontainers.image.source="https://github.com/nodeless-dev/HolyArrs" \
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.version="@VERSION@"
ENV container=oci HOLYARRS_UPDATES=off
EXPOSE 6262
VOLUME ["/config"]
HEALTHCHECK --interval=30s --timeout=6s --start-period=30s --retries=3 CMD ["/holyarrs", "-healthcheck"]
ENTRYPOINT ["/holyarrs"]
CMD ["-config", "/config"]
