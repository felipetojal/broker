# Relatório de testes de carga (R12)

* **Data:** 30/11/2026 14:28 -03
* **Máquina geradora de carga:** linux/amd64, 12 CPUs lógicas, 15.5 GiB de memória, AMD Ryzen 5 5500
* **Alvo:** `http://localhost`, ativo PETR4
* **Tempo de envio por cenário:** 30s

## Método

Cada usuário virtual tem conta, sessão e WebSocket próprios e envia ordens limitadas de 1 ação ao mesmo preço, alternando compra e venda. A carga pretendida é `usuários × taxa`. Após o envio, o teste espera as respostas, cancela o que restou no livro e confere se o total de dinheiro e de ações das contas foi conservado.

* **Tempo de resposta:** do envio da ordem à resposta `accepted` ou `error`.
* **Tempo de negociação:** do envio da ordem que provocou o negócio até a primeira notificação recebida. Inclui matching, fila e gravação em lote (até 2 s).
* **Vazão:** quantidade dividida pelo tempo do primeiro envio à última resposta ou negócio (no mínimo, o tempo de envio).

## Vazão

| # | Usuários | Ordens/s por usuário | Enviadas | Aceitas | Recusadas | Sem resposta | Conexões perdidas | Ordens aceitas/s | Negócios | Negócios/s | Consistência |
|---|---|---|---|---|---|---|---|---|---|---|---|
| 1 | 5 | 2 | 301 | 301 | 0 | 0 | 0 | 10.0 | 149 | 4.9 | DIVERGENTE: saldo 5000000→4999800, ações 500→502, reservado 0 (outros participantes no ativo?) |
| 2 | 20 | 2 | 1200 | 1200 | 0 | 0 | 0 | 40.0 | 600 | 18.9 | OK |
| 3 | 50 | 2 | 3001 | 3001 | 0 | 0 | 0 | 100.0 | 1282 | 40.9 | DIVERGENTE: saldo 49999800→49999700, ações 5002→5003, reservado 0 (outros participantes no ativo?) |
| 4 | 100 | 2 | 6001 | 6001 | 0 | 0 | 0 | 106.2 | 1103 | 19.5 | DIVERGENTE: saldo 99999700→99999600, ações 10003→10004, reservado 0 (outros participantes no ativo?) |
| 5 | 100 | 20 | 59999 | 42772 | 0 | 17227 | 0 | 129.6 | 21061 | 63.9 | DIVERGENTE: saldo 99999600→99999900, ações 10004→10001, reservado 0 (outros participantes no ativo?) |

## Latência (ms)

| # | Usuários | Conexão de todos | Resposta média | p50 | p95 | p99 | máx. | Negociação média | p50 | p95 | p99 | máx. |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| 1 | 5 | 1 | 19.0 | 5.3 | 16.3 | 517.5 | 735.3 | 1111.7 | 1300.2 | 1962.8 | 2302.6 | 2342.7 |
| 2 | 20 | 12 | 4.7 | 4.6 | 7.6 | 21.0 | 112.8 | 1043.7 | 1050.9 | 1969.5 | 1986.1 | 2052.4 |
| 3 | 50 | 22 | 121.3 | 5.5 | 1167.9 | 1852.3 | 2036.3 | 803.8 | 676.1 | 1909.4 | 2438.5 | 2682.1 |
| 4 | 100 | 25 | 8263.4 | 4212.3 | 25713.6 | 26363.5 | 26505.7 | 4800.7 | 850.5 | 25276.0 | 26505.6 | 27110.5 |
| 5 | 100 | 13 | 183216.0 | 188691.2 | 301431.6 | 307416.6 | 308767.9 | 184876.3 | 189680.2 | 301641.6 | 307284.8 | 308565.4 |

## CPU e memória

Amostras durante o envio e o escoamento. Em CPU, 100% equivale a um núcleo.

| # | Usuários | Componente | Amostras | CPU média | CPU máxima | Memória máxima |
|---|---|---|---|---|---|---|
| 1 | 5 | broker-motor_p-1 | 12 | 0.6% | 1.0% | 253.6 MiB |
| 1 | 5 | broker-nginx-1 | 12 | 0.1% | 0.1% | 12.5 MiB |
| 1 | 5 | broker-postgres-1 | 12 | 1.3% | 2.2% | 59.8 MiB |
| 1 | 5 | broker-rabbitmq-1 | 12 | 21.0% | 136.4% | 188.4 MiB |
| 2 | 20 | broker-motor_p-1 | 12 | 2.0% | 2.9% | 254.4 MiB |
| 2 | 20 | broker-nginx-1 | 12 | 0.3% | 0.4% | 13.3 MiB |
| 2 | 20 | broker-postgres-1 | 12 | 4.3% | 7.4% | 79.7 MiB |
| 2 | 20 | broker-rabbitmq-1 | 12 | 34.2% | 138.3% | 191.0 MiB |
| 3 | 50 | broker-motor_p-1 | 12 | 7.8% | 11.8% | 290.8 MiB |
| 3 | 50 | broker-nginx-1 | 12 | 1.5% | 2.2% | 15.6 MiB |
| 3 | 50 | broker-postgres-1 | 12 | 16.2% | 23.1% | 95.5 MiB |
| 3 | 50 | broker-rabbitmq-1 | 12 | 24.7% | 154.7% | 188.8 MiB |
| 4 | 100 | broker-motor_p-1 | 20 | 13.8% | 25.7% | 309.0 MiB |
| 4 | 100 | broker-nginx-1 | 20 | 4.2% | 10.5% | 19.7 MiB |
| 4 | 100 | broker-postgres-1 | 20 | 20.4% | 44.0% | 116.6 MiB |
| 4 | 100 | broker-rabbitmq-1 | 20 | 35.5% | 151.3% | 191.8 MiB |
| 5 | 100 | broker-motor_p-1 | 107 | 9.8% | 24.8% | 291.6 MiB |
| 5 | 100 | broker-nginx-1 | 107 | 2.9% | 14.4% | 19.8 MiB |
| 5 | 100 | broker-postgres-1 | 107 | 17.4% | 33.4% | 190.8 MiB |
| 5 | 100 | broker-rabbitmq-1 | 107 | 35.9% | 163.7% | 191.9 MiB |

## Comportamento observado

* A maior vazão foi de **129.6 ordens aceitas por segundo**, com 100 usuários a 20 ordens/s cada.
* Cenário 1: carga pretendida de 10 ordens/s, 10.0 enviadas e 10.0 aceitas por segundo; p95 de resposta de 16 ms.
* Cenário 2: carga pretendida de 40 ordens/s, 40.0 enviadas e 40.0 aceitas por segundo; p95 de resposta de 8 ms.
* Cenário 3: carga pretendida de 100 ordens/s, 100.0 enviadas e 100.0 aceitas por segundo; p95 de resposta de 1168 ms.
* Cenário 4: carga pretendida de 200 ordens/s, 200.0 enviadas e 106.2 aceitas por segundo; p95 de resposta de 25714 ms. **Sobrecarga:** o sistema processou menos de 90% da carga pretendida.
* Cenário 5: carga pretendida de 2000 ordens/s, 1999.9 enviadas e 129.6 aceitas por segundo; p95 de resposta de 301432 ms. **Sobrecarga:** o sistema processou menos de 90% da carga pretendida. Houve 0 ordens recusadas, 17227 sem resposta, 0 falhas de envio e 0 conexões encerradas.

## Limitações

* Uma execução por cenário: os números variam entre execuções e máquinas.
* O gerador de carga roda na mesma máquina dos serviços quando o alvo é local, e disputa CPU com eles.
* Todas as ordens usam um único ativo e o mesmo preço; o livro não chega a ficar profundo.
* O banco acumula dados entre os cenários.
* As latências consideram só as ordens respondidas; em sobrecarga, as sem resposta ficam de fora.

Dados completos em `resultados.json`.
