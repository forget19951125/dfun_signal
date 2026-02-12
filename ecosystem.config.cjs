module.exports = {
  apps: [
    {
      name: 'dfun_signal',
      script: './dfun_signal_linux',
      env: { NODE_ENV: 'production' },
      instances: 1,
      autorestart: true,
      watch: false,
      max_memory_restart: '200M',
      error_file: './logs/dfun_signal-error.log',
      out_file: './logs/dfun_signal-out.log',
    },
  ],
};
