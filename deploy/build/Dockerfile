# 统一工作台镜像：包含 api/worker/migrate/web 四个入口与前端静态资源。
# 二进制由宿主机交叉编译产出（见 Makefile docker-build），保持镜像层薄且可复现。
FROM alpine:latest

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -g 10001 workbench \
    && adduser -D -u 10001 -G workbench -h /app workbench

WORKDIR /app
COPY deploy/build/bin/ /app/
COPY web/dist/ /app/web/

USER 10001:10001

# 默认启动 API；worker/migrate/web 通过 compose/K8s 的 command 覆盖。
ENTRYPOINT ["/app/workbench-api"]
EXPOSE 8080
