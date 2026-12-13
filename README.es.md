# urex

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/urex.svg)](https://pkg.go.dev/code.hybscloud.com/urex)
[![Benchmarks](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/urex/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/urex)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | [简体中文](README.zh-CN.md) | **Español** | [日本語](README.ja.md) | [Français](README.fr.md)

`urex` es un runtime de Go para E/S de red asíncrona en Linux. Una sola goroutine dirige el bucle de `io_uring` y llama a tus manejadores a medida que terminan las operaciones. Mientras hay una escritura en curso en una conexión, el bucle puede atender lecturas en otra.

## Un servidor de eco TCP

El manejador de eco devuelve cada bloque de bytes por la conexión en la que lo recibió. En `func serve(ctx context.Context) error`, usa `NewEchoHandler(nil)` para que `ListenAndServe` vincule el manejador al runtime que crea.

```go
echo := urex.NewEchoHandler(nil)
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

Ejecuta el programa completo y conéctate desde otra terminal con `nc 127.0.0.1 9000`. Escribe `hello` y pulsa Intro para ver el eco. Ctrl+C en la terminal del servidor lo detiene. [Instalación](#instalación) · [Programa completo](examples/echo/README.md#run-the-server)

## De bytes a mensajes

Con TCP, una línea puede llegar repartida entre varias lecturas, y una sola lectura puede contener varias líneas. Para contarlas y devolverlas completas, añade `fmt` a las importaciones del programa y sustituye la instrucción `return` anterior por este código.

```go
var lines int
mux := new(urex.ServeMux)
mux.OnData(func(context.Context, urex.Conn, []byte) { lines++ })
mux.Handle(echo)
handler := urex.Apply(mux, urex.MessageBoundaryMiddleware(urex.LineBoundary()))

err := urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
fmt.Printf("lines=%d\n", lines)
return err
```

`ServeMux` implementa `Handler`, así que `Apply` puede envolverlo con un `Middleware` que separa líneas. Si `he` y `llo\n` llegan en dos lecturas, `ServeMux` recibe `hello\n` en una sola llamada. Después invoca los callbacks de datos en el orden de registro. Primero se incrementa el contador y luego el manejador de eco recibe la misma línea, con el salto final.

Envía `hello`, una línea en blanco y `bye`, pulsando Intro después de cada línea. Cuando hayas recibido los tres ecos, detén el servidor. Verás `lines=3` en su terminal. [Servidor con contador](docs/middleware/README.md#count-and-echo-lines) · [Respuestas en mayúsculas](examples/request-reply/README.md) · [Formatos de trama](docs/middleware/README.md#matching-the-wire-format)

`Framed` envía y recibe mensajes en el formato `framer.BinaryStream`. El prefijo indica la longitud de la carga útil, de modo que un mensaje vacío ocupa un byte (`0x00`). Usa `ByteStream` cuando tu protocolo defina su propia codificación. Con ambos transportes, el servidor puede seguir respondiendo tras el fin normal de la entrada (EOF). [Ejemplo con tramas](examples/native-framed/README.md) · [Responder después de EOF](examples/guarded-runtime/README.md) · [Flujos de bytes y datagramas](docs/transports.md)

UDP conserva los límites y la dirección de origen de cada datagrama, incluso cuando la carga está vacía. [Ejemplos de datagramas](examples/README.md#observe-packet-boundaries)

## Búferes y reintentos

El búfer de entrada de `HandleData` solo es válido mientras se ejecuta el callback. Para escrituras TCP no vacías, `Runtime.Send` copia los bytes que acepta, así que puedes reutilizar tu propio búfer de envío en cuanto termine la llamada.

| Llamada | Resultado | Siguiente paso |
|---|---|---|
| `Runtime.Send` | `nil` | El runtime ha puesto la escritura en cola o la ha enviado al núcleo. `HandleWritten` te avisa cuando termine. |
| `Runtime.Send` | `iox.ErrWouldBlock` | El runtime ya ha aceptado los bytes. Deja que `Poll` reintente el envío al núcleo mientras la conexión siga abierta. Si vuelves a enviar los datos, podrías duplicar la escritura. |
| `Runtime.Send` | `ErrSendQueueFull` | El runtime ha rechazado los datos antes de copiarlos. Si caben en `MaxPendingSendBytes`, reintenta tras `HandleWritten` en esa conexión y comprueba el resultado. Divide los envíos de mayor tamaño. |
| `ByteStream.Borrow` | `iox.ErrWouldBlock` | Aún no has obtenido un búfer de escritura. Conserva los datos y vuelve a solicitarlo cuando haya espacio. |

El manejador de eco comunica `ErrSendQueueFull` a `HandleError` y descarta ese bloque. Para reintentar en tu propio manejador, guarda una copia en un búfer de capacidad limitada antes de salir de `HandleData`. `HandleWritten` indica que ha terminado una escritura local. Si necesitas saber que el otro extremo procesó el mensaje, pídele una confirmación.

El `Record` sellado sigue a tu cargo hasta que `Framed.TrySend` tenga éxito. Llama a `Observe` en el `Receipt` que recibes. `Done` indica que el resultado local (`Err`) es definitivo. El contador de bytes de carga útil (`Written`) puede seguir aumentando hasta que el runtime libere los bloques (`Released`). Llama a `Receipt.Return` cuando ambos indicadores estén activos.

Una trama vacía tiene cabecera y cero bytes de carga útil. Aunque el envío falle con `Written == 0`, el otro extremo puede haber recibido el mensaje vacío completo. [Recibos de envío](docs/native.md#output) · [Qué puede recibir el otro extremo](examples/native-framed/README.md#what-the-receiver-can-see-after-a-failed-send)

<a name="design-principles"></a>

## Elegir una API de E/S

En el modelo Proactor, envías una operación y atiendes su finalización más adelante. Elige la interfaz según quién dirija el bucle y cómo deba recibir tu código el resultado. [El patrón Proactor](https://www.dre.vanderbilt.edu/~schmidt/PDF/Proactor.pdf)

| API | Función |
|---|---|
| [`Runtime`](agents/surfaces/runtime.md) | Gestiona conexiones TCP, datagramas UDP y temporizadores. Usa `Run` o controla el bucle con `Start` y `Poll`. El runtime conserva la propiedad de los sockets aceptados. Procura que los callbacks sean breves. |
| [`Backend`](agents/surfaces/backend.md) | Envía operaciones de un solo resultado y reconoce cada finalización por su token. Conserva los búferes de E/S ordinaria hasta que observes la finalización de la operación. Si `AcceptOp` u `OpenAtOp` tiene éxito, recibes un descriptor que debes transferir o cerrar. |
| [`LoopBackend`](agents/surfaces/loop-backend.md) | Deja que un `takt.Loop` reanude un cálculo suspendido al completarse una operación de un solo resultado. Para llamar a `Loop.Drain` antes de que terminen las operaciones, registra los tokens nativos que devuelve `LoopBackend.Submit` y conserva cada búfer hasta recibir la finalización correspondiente. |
| [`StreamBackend`](agents/surfaces/stream.md) | Recibe conexiones o lecturas sucesivas con una sola suscripción. Comprueba `HasValue` incluso en el último evento (`More == false`). Si `Value.HasBuffer` es verdadero, la recepción indica el grupo y el identificador del búfer, incluso en caso de error. Transfiere o cierra cada socket aceptado. |

Consulta el [índice de tareas](agents/INDEX.md) para saber qué recursos quedan a cargo de tu código y cuándo puedes liberarlos. [Políticas de conexión](docs/policy.md) · [Ejemplos por tarea](examples/README.md)

## De un callback a un protocolo

Para devolver un solo bloque y cerrar la conexión, importa `code.hybscloud.com/kont` y sustituye el cuerpo de `serve` en el servidor de eco TCP original.

```go
echo := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
		return urex.SendThen(conn, data, urex.PerformClose(conn))
	})
})
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

`NewEffHandler` inicia un `kont.Eff` por cada conexión aceptada. `RecvBind` proporciona el primer bloque. Con `SendThen`, el cierre solicitado por `PerformClose` tiene lugar cuando termina la escritura local. [Devolver un bloque y cerrar](examples/effect-protocol/README.md)

Imagina ahora que un cliente envía por TCP una clave de dos bytes para consultar un sensor y cierra su lado de escritura. Un tercer byte invalidaría la petición, así que el servidor espera al EOF de entrada para consultar la lectura en memoria. Con `ByteStream` aún puede responder. Si tiene que esperar a que se libere un búfer, conserva el resultado y vuelve a comprobar el permiso de envío en el siguiente intento.

| Qué necesitas hacer | Cómo hacerlo |
|---|---|
| Reconocer una clave completa · [`tempo`](https://code.hybscloud.com/tempo) | Combina con `tempo.Both` los estados de la clave y del EOF. En `OnData`, usa `Step` para guardar hasta dos bytes y marcar el exceso de datos. En `OnEnd`, registra el EOF de `urex.Input`. Lee ambos estados con `Observe`. |
| Describir la consulta y la respuesta · [`sess`](https://code.hybscloud.com/sess) | Empareja el `sess.ExprSendThen` del manejador de peticiones con el `sess.ExprRecvBind` del rol que hace la consulta. Para la respuesta, ese segundo rol envía y el manejador recibe. `sess.RunExpr` devuelve un resultado por cada rol local. Entrega el del manejador al código que escribe en el socket. |
| Esperar espacio para enviar · [`kont`](https://code.hybscloud.com/kont) | Expresa la escritura del valor obtenido con `kont.ExprPerform` y usa `takt.Step` para obtener la suspensión. Si `ByteStream.Borrow` devuelve `iox.ErrWouldBlock`, consérvala. En el siguiente intento podrás enviar el mismo valor sin repetir la consulta. |
| Comprobar el permiso de envío vigente · [`cove`](https://code.hybscloud.com/cove) | Antes de cada intento, consulta el permiso vigente con `Policy.Local` y comprueba la escritura pendiente con `cove.CheckSuspensionExpr`. Si el extremo de la conexión ya no está activo o el permiso se ha revocado, descarta la suspensión. |

Desde la goroutine que ejecuta `Runtime.Poll`, pasa el despachador y la suspensión comprobada a `takt.AdvanceSuspension`. Cuando `ByteStream.TrySend` acepte el registro, conserva el recibo aunque cambie el permiso. Devuélvelo con `Receipt.Return` una vez que se cumplan `Done` y `Released`.

### Ejecutar el servicio de consulta

Crea el directorio `lookup` en el módulo de tu aplicación y copia allí `main.go` y `reply.go` del ejemplo TCP con control de permisos. Añade esta tabla y esta función al nivel de paquete en `reply.go`. En `prepareReply`, sustituye la definición de `worker` por `worker := sess.ExprRecvBind(lookup)`. [Servidor](examples/guarded-runtime/main.go) · [Protocolo](examples/guarded-runtime/reply.go)

```go
var readings = map[[2]byte]byte{
	{0x07, 0x35}: 42,
	{0x07, 0x36}: 0,
}

func lookup(key [2]byte) kont.Expr[struct{}] {
	reply := [2]byte{1, 0}
	if value, ok := readings[key]; ok {
		reply = [2]byte{0, value}
	}
	return sess.ExprSendThen(reply, sess.ExprCloseDone(struct{}{}))
}
```

Desde `lookup`, inicia el servidor con `go run . -listen 127.0.0.1:9000`. En otra terminal, usa netcat de OpenBSD para enviar la clave y cerrar el lado de escritura del cliente. [Manual de netcat de OpenBSD](https://man.openbsd.org/nc#N)

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

El comando envía la clave `07 35` y muestra `00 2a`. El byte de estado `00` indica que la clave existe, y `2a` es la lectura, 42 en decimal. Reinicia el servidor para cada consulta. Cambia la segunda secuencia de escape octal a `\066` para consultar `07 36` (lectura cero, `00 00`) o a `\067` para consultar `07 37` (clave desconocida, `01 00`).

Si la clave tiene una longitud incorrecta o se revoca el permiso antes de reintentar el envío, el cliente recibe EOF sin respuesta. [Reintentos y revocación](examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait) · [Ejecutar un cálculo con takt](examples/runner/README.md)

## Reintentar una solicitud si se pierde la respuesta

Aunque el servidor termine de escribir la respuesta, puede que el cliente nunca la reciba. En el [protocolo de salas](examples/match/README.md), un jugador pide una plaza en el grupo 0. El [lobby](lobby) devuelve `PoolFull`. La respuesta se pierde y luego se libera una plaza.

El jugador usa el código `0x2101` en la primera solicitud y la ruta `/match/fill` al reintentar. Con [dispatch](dispatch/example_test.go) puedes registrar los dos nombres para una misma acción o elegir solo uno.

El servidor vuelve a comprobar el permiso. Si el jugador sigue autorizado y repite la solicitud en la misma sesión con el número de secuencia 1, obtiene el resultado original, `PoolFull`. Con una nueva solicitud que lleve el número 2 puede conseguir la plaza. En el [ejemplo de visibilidad](examples/testdata/roomview/README.md), dos jugadores pueden verse en cuanto comparten sala, aunque ninguno se mueva.

Con [lobby.NewWithPolicy](lobby/example_test.go) puedes dar prioridad a la sala abierta con menos ocupantes o exigir una invitación mientras haya algún jugador con plaza.

## Instalación

```sh
go get code.hybscloud.com/urex
```

Usa Go 1.27 o posterior y Linux 6.18 o posterior con `io_uring` habilitado. Las arquitecturas compatibles son amd64, arm64, riscv64 y loong64. La compilación predeterminada para arm64 requiere FEAT_LSE2. Para producción y pruebas de rendimiento, usa el compilador de Go con intrínsecos de `atomix`, que inserta las operaciones atómicas en el punto de llamada. [Versiones del compilador](https://github.com/hayabusa-cloud/go/releases)

Reserva 64 MiB de memoria bloqueable por cada anillo con la configuración predeterminada, o 128 MiB para ejecutar los dos extremos del ejemplo con tramas bajo una misma cuenta. [Configuración y mediciones de rendimiento](docs/performance.md)

El proyecto se inspira en [sox](https://code.hybscloud.com/sox).

## Licencia

[Licencia MIT](LICENSE).

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
