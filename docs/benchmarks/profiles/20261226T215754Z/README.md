# Perfil local de rendimiento

- Fecha (UTC): 2026-12-26T21:58:27Z
- Hardware: Apple M1 Pro, 10 CPUs, 16.0 GB RAM, Darwin 27.2.0
- Version: go1.27.5 commit=c203f0d k6=v2.4.0
- Configuracion de carga: vus=4 duration=30s think_time_s=0.1 rate_limit_requests=600000 scenario=baseline
- Perfilado: `NEXO_PROFILE_ADDR=0.0.0.0:6060` solo en el stack local `nexo-bench`

## Recursos observados durante la carga

- CPU: 4.54 s
- Memoria: 26.45 MB
- GC: 55.51 ciclos
- Conexiones SQL adquiridas (max): 4.00
- Outbox pendientes (max): 113.00
- Outbox antiguedad maxima: 2.20 s

## Perfiles

- `cpu.pprof` y `cpu-top.txt` (perfil de CPU de 10s)
- `heap.pprof` y `heap-top.txt`
- `goroutine.pprof` y `goroutine-top.txt`
- `k6.log` y `k6-summary.json`
