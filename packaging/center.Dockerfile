FROM scratch
COPY wcdog-center-linux-amd64 /wcdog-center
USER 65532:65532
EXPOSE 8787
ENTRYPOINT ["/wcdog-center", "-data", "/data", "-listen", "0.0.0.0:8787", "-cert", "/tls/fullchain.pem", "-key", "/tls/private.key"]
