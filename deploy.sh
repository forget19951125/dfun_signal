#!/bin/bash
# 部署到 165.154.231.158
# 用法: ./deploy.sh
# 若需密码：SSHPASS=你的密码 ./deploy.sh  （需安装 sshpass: brew install sshpass）

set -e
cd "$(dirname "$0")"

HOST="ubuntu@165.154.231.158"
REMOTE_DIR="~/dfun_signal"

echo ">>> 构建 Linux 二进制..."
GOOS=linux GOARCH=amd64 go build -o dfun_signal_linux ./cmd

echo ">>> 上传到服务器（先停服再替换，避免覆盖运行中二进制失败）..."
if [ -n "$SSHPASS" ] && command -v sshpass &>/dev/null; then
  sshpass -e scp -o StrictHostKeyChecking=no dfun_signal_linux ${HOST}:${REMOTE_DIR}/dfun_signal_linux.new
  sshpass -e ssh -o StrictHostKeyChecking=no -o StrictHostKeyChecking=no ${HOST} "cd ~/dfun_signal && pm2 stop dfun_signal && mv dfun_signal_linux.new dfun_signal_linux && pm2 start dfun_signal"
else
  scp dfun_signal_linux ${HOST}:${REMOTE_DIR}/dfun_signal_linux.new
  ssh ${HOST} "cd ~/dfun_signal && pm2 stop dfun_signal && mv dfun_signal_linux.new dfun_signal_linux && pm2 start dfun_signal"
fi

echo ">>> 部署完成"
