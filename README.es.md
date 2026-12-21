# urex

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/urex.svg)](https://pkg.go.dev/code.hybscloud.com/urex)
[![Benchmarks](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/urex/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/urex)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

E/S asíncrona de red y archivos en Go para Linux.

[English](README.md) | [简体中文](README.zh-CN.md) | **Español** | [日本語](README.ja.md) | [Français](README.fr.md)

## Descripción general

El paquete `urex` es una biblioteca de Go para crear servicios TCP y UDP y realizar operaciones asíncronas de E/S con archivos en Linux mediante `io_uring`.

Imagina un servidor que recibe un comando por línea. Un cliente ha enviado medio comando, otro espera una respuesta y un tercero acaba de conectarse. Una sola goroutine puede atender a los tres. Ejecuta el bucle de eventos de `Runtime`, que envía las operaciones de E/S al núcleo e invoca los manejadores a medida que se completan.

Empieza con un manejador de eco que devuelva los bytes que recibe. Añade un middleware que los agrupe en líneas y después define un protocolo que responda a un comando a la vez en cada conexión. El bucle de eventos sigue siendo el mismo.

La clave de un sensor puede llegar por partes y la lectura puede cambiar mientras el servidor espera para responder. En el [servicio de consulta](#ejecutar-el-servicio-de-consulta), el servidor usa [tempo](https://code.hybscloud.com/tempo) para reconocer una solicitud completa y consulta la lectura una sola vez. Si la escritura tiene que esperar, [kont](https://code.hybscloud.com/kont) mantiene pendiente el envío de la respuesta original. Antes de cada intento, [cove](https://code.hybscloud.com/cove) comprueba si el cliente sigue autorizado a recibirla.

Para controlar directamente cada operación sobre un archivo o un socket, usa [`Backend`](#elegir-una-api-de-es).

[Servidor de eco TCP](#un-servidor-de-eco-tcp) · [Paquetes UDP](#mensajes-tcp-y-paquetes-udp) · [Lectura de archivos](#leer-un-archivo) · [Ejemplos por tarea](examples/README.md)

## Instalación

Los ejemplos requieren Go 1.27 o posterior y Linux 6.18 o posterior con `io_uring` habilitado. Comprueba la arquitectura y el límite de memoria bloqueable en los [requisitos de plataforma](#requisitos-de-plataforma).

Si ya tienes un módulo de Go, ejecuta `go get code.hybscloud.com/urex`. Para seguir los ejemplos desde cero, abre dos terminales en la misma máquina. Usa la primera para el servidor y la segunda para el cliente. En la terminal del servidor, crea un módulo para los ejemplos.

```sh
mkdir echo
cd echo
go mod init example.com/echo
go get code.hybscloud.com/urex
```

## Un servidor de eco TCP

Un servidor de eco devuelve lo que escribes. Guarda el [ejemplo completo](examples/echo/README.md#run-the-server) en `main.go` dentro del directorio `echo`. Copia todo el archivo, incluidas las importaciones. Estas dos funciones muestran cómo funciona el servidor.

```go
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if err := serve(ctx); err != nil && err != context.Canceled {
		log.Fatal(err)
	}
}

func serve(ctx context.Context) error {
	echo := urex.NewEchoHandler(nil)
	return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
}
```

`main` pasa un contexto a `serve` para que puedas detener el servidor con Ctrl+C. Con `NewEchoHandler(nil)`, `ListenAndServe` crea el runtime y lo vincula al manejador.

**Terminal del servidor** — Ejecuta el programa desde `echo`. El servidor espera conexiones en el puerto `9000` de tu máquina (`127.0.0.1`) sin imprimir nada.

```sh
go run .
```

**Terminal del cliente** — Usa netcat de OpenBSD (`nc`) como cliente TCP. Envía al servidor lo que escribes y muestra la respuesta.

```sh
nc 127.0.0.1 9000
```

Escribe `hello` y pulsa Intro. En una terminal típica verás `hello` dos veces. La primera línea es la que escribiste y la segunda es la respuesta del servidor.

Deja este cliente conectado. Abre una tercera terminal, ejecuta el mismo comando `nc`, escribe `world` y pulsa Intro. Solo el nuevo cliente recibe `world` de vuelta. Pulsa Ctrl+C en la terminal del servidor para cerrar ambas conexiones. Si `nc` sigue esperando que escribas en alguna de las terminales de cliente, pulsa Ctrl+C también allí.

### Cómo atiende el servidor una conexión

1. Cuando se conecta un cliente, el runtime acepta el socket y llama a `HandleAccept` con un valor `Conn` que identifica la conexión.
2. Cuando llegan datos, `HandleData` recibe ese mismo `Conn` y un segmento de bytes. El manejador de eco pasa ambos a `Runtime.Send` y devuelve el control al bucle para que atienda a otros clientes.
3. Al completarse la escritura local, el runtime llama a `HandleWritten` con la conexión y el número de bytes escritos. El cliente puede seguir enviando datos por la misma conexión.

El bucle de eventos ejecuta un callback a la vez. Procura que cada uno sea breve para que el bucle pueda atender a los demás clientes. [Eventos del manejador](handler.go)

## De bytes a mensajes

Supongamos que quieres contar las líneas que envían los clientes. Si contaras las llamadas a `HandleData`, contarías las lecturas de TCP. Una lectura podría contener solo `"he"` y la siguiente, `"llo\n"`. Juntas forman una línea. Aquí `\n` representa el salto de línea que envías al pulsar Intro.

Coloca un decodificador de líneas entre el socket y el manejador. Esa es la función del *middleware* en este ejemplo. En `main.go`, añade `"fmt"` a las importaciones. Conserva `main` y la firma de `serve`. Sustituye solo el cuerpo de `serve` por este código.

```go
echo := urex.NewEchoHandler(nil)
var lines int
mux := new(urex.ServeMux)
mux.OnData(func(context.Context, urex.Conn, []byte) { lines++ })
mux.Handle(echo)
splitLines := urex.MessageBoundaryMiddleware(urex.LineBoundary())
handler := urex.Apply(mux, splitLines)

err := urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
fmt.Printf("lines=%d\n", lines)
return err
```

`splitLines` acumula bytes hasta que `LineBoundary` encuentra un salto de línea. `urex.Apply` coloca este paso antes de `ServeMux`, que llama a los manejadores en el orden en que los registraste. Por cada línea completa, primero se incrementa el contador y luego el manejador de eco devuelve la línea con el salto final.

Así podría entregar TCP las líneas `hello`, una línea en blanco y `bye`. La segunda lectura completa `hello`, entrega la línea en blanco y deja `"by"` pendiente hasta la siguiente lectura.

| Bytes de esta lectura | Líneas entregadas al multiplexor | Total de líneas |
|---|---|---|
| `"he"` | Ninguna todavía | 0 |
| `"llo\n\nby"` | `"hello\n"` y `"\n"` | 2 |
| `"e\n"` | `"bye\n"` | 3 |

Vuelve a ejecutar `go run .` y conéctate con `nc 127.0.0.1 9000`. Escribe `hello` y pulsa Intro. Pulsa Intro otra vez para enviar una línea en blanco. Escribe `bye` y pulsa Intro. Cuando recibas las tres respuestas, pulsa Ctrl+C en la terminal del servidor. Allí verás `lines=3`. Si el cliente sigue esperando, pulsa Ctrl+C en su terminal. [Servidor con contador](docs/middleware/README.md#count-and-echo-lines) · [Formatos de mensajes](docs/middleware/README.md#matching-the-wire-format)

## De un callback a un protocolo

Ahora cada línea es una solicitud. El servidor convierte `hello` en `HELLO`, envía la respuesta y espera otra línea. Esa secuencia es el *protocolo*. Conserva el decodificador de líneas y cambia lo que haces con cada línea.

En `main.go`, quita `"fmt"` si lo añadiste para el contador. Importa `"bytes"` y [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont). Vuelve a sustituir el cuerpo de `serve`.

```go
upper := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.EffRequestReplyProtocol(conn, bytes.ToUpper)
})
splitLines := urex.MessageBoundaryMiddleware(urex.LineBoundary())
handler := urex.Apply(upper, splitLines)
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
```

Reinicia el servidor con `go run .` y vuelve a conectarte con `nc 127.0.0.1 9000`. Escribe `hello` y `bye` y pulsa Intro después de cada línea. Mantén abierta la conexión para leer `HELLO` y `BYE`. `bye` es una petición más. Cuando termines, pulsa Ctrl+C en la terminal del servidor y también en la del cliente si sigue esperando.

`EffRequestReplyProtocol` recibe una línea, aplica `bytes.ToUpper`, envía el resultado y espera la siguiente línea. Para cambiar el comportamiento del servicio, pasa tu propia función de tipo `func([]byte) []byte`. [Ejemplo de solicitud y respuesta](examples/request-reply/README.md)

`NewEffHandler` llama a la función una vez por conexión. `conn` identifica al cliente. La función devuelve un [`kont.Eff`](https://code.hybscloud.com/kont) que describe el siguiente paso. Mientras una conexión espera una operación de E/S, el bucle puede atender a otra.

Una sola lectura puede devolver las dos líneas juntas, `"hello\nbye\n"`. Si la segunda línea llega mientras el protocolo espera a que termine la escritura local de `"HELLO\n"`, `EffHandler` guarda una copia de esa línea en la cola. Cuando `HandleWritten` reanuda el protocolo, la siguiente recepción ya tiene esa línea disponible. [Entrada en cola](effhandler_internal_test.go)

### Probar el protocolo sin un socket

En una prueba puedes hacer el papel del runtime. Entrega `"hello\n"` al protocolo, examina la respuesta que quiere enviar y avísale de que se han escrito los seis bytes. El último es el salto de línea. Usa `1` como identificador de conexión.

[`kont.Reify`](https://code.hybscloud.com/kont) convierte el protocolo en una expresión que puedes ejecutar paso a paso. [`kont.StepExpr`](https://code.hybscloud.com/kont) avanza hasta la primera recepción. El resultado `recv` es una *suspensión*. Guarda la operación pendiente y el código que se ejecutará cuando le proporciones el resultado.

Crea `protocol_test.go` junto a `main.go`. Declara `package main` e importa `"bytes"`, `"fmt"`, [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) y `"code.hybscloud.com/urex"`. Coloca el siguiente código dentro de `func Example()`.

```go
protocol := urex.EffRequestReplyProtocol(1, bytes.ToUpper)
_, recv := kont.StepExpr(kont.Reify(protocol))

_, send := recv.Resume([]byte("hello\n"))
reply := send.Op().(urex.SendDataOp).Data
fmt.Printf("%q\n", reply)

_, next := send.Resume(len(reply))
fmt.Printf("%T\n", next.Op())
next.Discard()
// Output:
// "HELLO\n"
// urex.RecvDataOp
```

Ejecuta `go test -run '^Example$' .` en `echo`. Go compara las dos líneas impresas con el comentario `// Output:`. Si coinciden, la prueba muestra `ok`.

La primera llamada a `Resume` proporciona los bytes que enviaría el cliente. Con `send.Op()` puedes examinar la escritura prevista. La segunda llamada a `Resume` proporciona el número de bytes escritos. El programa imprime el tipo de la siguiente operación para que compruebes que el servidor vuelve a estar listo para recibir.

| Llamada | Siguiente paso del protocolo | Salida esperada |
|---|---|---|
| `recv.Resume([]byte("hello\n"))` | Prepara la respuesta en mayúsculas. | `"HELLO\n"` |
| `send.Resume(len(reply))` | Espera la línea siguiente. | `urex.RecvDataOp` |

Cada suspensión se puede reanudar una sola vez. En este ejemplo, cada llamada a `Resume` devuelve otra suspensión. La prueba termina tras una respuesta, así que `next.Discard()` descarta la recepción pendiente. [Pruebas del protocolo](protocol_test.go)

### Un intercambio por conexión

Para cerrar la conexión tras una sola respuesta, indica en el protocolo qué hacer después de escribir. Esta versión devuelve el primer bloque de bytes que lee, que podría ser solo parte de una línea.

Conserva la importación de [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) en `main.go` y quita `"bytes"` si lo añadiste para convertir el texto a mayúsculas. Sustituye el cuerpo de `serve` por este código.

```go
echo := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
		return urex.SendThen(conn, data, urex.PerformClose(conn))
	})
})
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

`RecvBind` pasa los bytes recibidos a la función. `SendThen` espera a que termine la escritura local antes de ejecutar `PerformClose`.

Reinicia el servidor con `go run .`. En la terminal del cliente, envía un byte con netcat de OpenBSD.

```sh
printf 'x' | nc 127.0.0.1 9000 | wc -c
```

`printf` envía un solo byte, `x`, sin salto de línea. El servidor devuelve ese byte y cierra la conexión. Al terminar la respuesta, `wc -c` muestra el número de bytes recibidos, `1`. Repite el comando para comprobar que el servidor sigue aceptando conexiones. [Devolver un bloque y cerrar](examples/effect-protocol/README.md)

Puedes usar el mismo enfoque para describir ambos lados del intercambio. [Cliente y servidor](examples/client-dual/README.md) · [Sesiones locales](examples/session-workflow/README.md)

<a name="design-principles"></a>

## Elegir una API de E/S

En los ejemplos anteriores, `ListenAndServe` se encarga del bucle de eventos. Internamente, `urex` sigue el [patrón Proactor](https://www.dre.vanderbilt.edu/~schmidt/PDF/Proactor.pdf). Envías una operación y procesas su resultado más tarde. Ese resultado se denomina *evento de finalización*. Elige la API según cómo quieras recibirlo.

| API | Uso en la aplicación |
|---|---|
| [`Runtime`](agents/surfaces/runtime.md) | Atiende conexiones, paquetes y temporizadores mediante callbacks. El runtime gestiona los sockets que acepta. |
| [`Backend`](agents/surfaces/backend.md) | Envía operaciones individuales, como la lectura de un archivo, y asocia cada resultado con su solicitud mediante un token. |
| [`LoopBackend`](agents/surfaces/loop-backend.md) | Deja que un [`takt.Loop`](https://code.hybscloud.com/takt) reanude un cálculo suspendido al completarse la operación de E/S. [Ejemplo de ejecución](examples/runner/README.md) |
| [`StreamBackend`](agents/surfaces/stream.md) | Suscríbete una vez para recibir una serie de eventos, como las sucesivas conexiones que llegan a un socket en escucha. |

### Controlar el bucle de eventos

Crea el runtime con `NewRuntime`, añade un socket en escucha con `Listen` y llama a `Run` para ejecutar el bucle. En un cliente TCP, `Connect` inicia la conexión y puedes enviar la primera solicitud desde `HandleConnect`. Con la API de manejadores TCP predeterminada, puedes usar `RegisterTimer` para que `HandleTicked` informe periódicamente del número de solicitudes.

Si tu aplicación ya tiene un bucle de eventos, llama a `Start` una vez y a `Poll` en cada iteración. Si no hay actividad y `Poll` devuelve [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox), realiza otra tarea o espera antes de volver a sondear. Al terminar, llama a `Shutdown` desde la misma goroutine. [Sondeo manual](examples/discard/README.md) · [Políticas de conexión](docs/policy.md)

### Mensajes TCP y paquetes UDP

Para transmitir mensajes binarios por TCP, `Framed` antepone a los datos de cada mensaje su longitud en formato `framer.BinaryStream`. Así el receptor sabe dónde termina un mensaje y comienza el siguiente. Si tu protocolo define su propia codificación, `ByteStream` permite trabajar directamente con los bytes. Con ambos transportes, el servidor puede responder después de que el cliente termine de escribir. [Intercambio de tramas](examples/native-framed/README.md) · [Flujos de bytes](docs/transports.md#raw-streams)

Un sensor puede enviar una lectura por paquete UDP. Cada datagrama conserva sus límites y su dirección de origen. El callback `DatagramOptions.OnPacket` recibe un `PacketView`. Si llamas `view` a ese parámetro, puedes leer los datos con `view.Bytes()` e identificar al remitente con `view.Info().Peer`. Para conservar el paquete tras el callback, llama a `Retain` y devuelve el búfer prestado con `Return` cuando termines.

Crea el manejador de paquetes con `NewDatagrams`, instala su `Middleware()` antes de construir el runtime y pasa a `BindFD` un socket UDP ya vinculado a una dirección. Si la llamada tiene éxito, el runtime se hace cargo del socket. [Configuración de UDP](docs/transports.md#addressed-datagrams) · [Intercambio de paquetes](examples/README.md#observe-packet-boundaries)

### Leer un archivo

Supongamos que recorres un archivo y de vez en cuando necesitas consultar datos más adelante. Con `Backend` puedes leer desde un desplazamiento concreto sin cambiar la posición de la lectura secuencial.

Empieza al principio de un archivo que contenga `abcdefghijklmnop`. Envía una operación `ReadOp` a la vez con un búfer de cuatro bytes. Un `Offset` de `-1` lee desde la posición actual y la adelanta. Los demás desplazamientos válidos cuentan los bytes desde cero al principio del archivo. En la tercera lectura, adelántate hasta la `m` en la posición `12`. La siguiente lectura secuencial sigue empezando en la `i`.

| `Offset` | Bytes leídos | Siguiente posición de la lectura secuencial |
|---|---|---|
| `-1` | `abcd` | 4 |
| `-1` | `efgh` | 8 |
| `12` | `mnop` | 8 |
| `-1` | `ijkl` | 12 |

Guarda el token que devuelve `Backend.Submit` cuando acepta la operación. Pasa un slice de longitud mayor que cero a `Backend.Poll(completions)`. Si no hay actividad, la llamada devuelve `(0, nil)`. Cuando devuelva `(n, nil)`, busca en `completions[:n]` el resultado cuyo `Completion.Token` coincida con el token guardado.

Mantén el archivo abierto y deja el búfer intacto hasta que termine la lectura. Comprueba el campo `Err` del resultado antes de usar `Value.Res` como número de bytes leídos. [Ejemplos con archivos](operation_test.go) · [Ciclo de vida de los recursos](agents/INDEX.md)

## Responder al terminar la entrada

El servidor que procesa líneas reconoce el final de cada solicitud por el salto de línea. El [servidor TCP con control de permisos](examples/guarded-runtime/README.md#follow-one-reply) espera exactamente dos bytes seguidos del fin de la entrada (EOF). El cliente envía los bytes `07 35` (en hexadecimal), cierra solo el lado de escritura y sigue leyendo. `ByteStream` entrega los bytes y señala el EOF por separado. Así, el servidor puede comprobar la longitud antes de invertir los bits del segundo byte y responder con `07 ca`.

Usa ahora esos dos bytes para identificar un sensor. Para la clave `07 35` queremos obtener una lectura de 42. También necesitamos distinguir una lectura de cero de un sensor desconocido. La respuesta reserva un byte para el estado y otro para la lectura.

### Ejecutar el servicio de consulta

1. Crea la carpeta `lookup` dentro de `echo`. Copia en ella los archivos [`main.go`](examples/guarded-runtime/main.go) y [`reply.go`](examples/guarded-runtime/reply.go) del servidor con control de permisos. Deja el archivo `main.go` del servidor de eco donde está.
2. En `lookup/reply.go`, busca `prepareReply`. Sustituye toda la asignación, desde `worker :=` hasta el `})` que cierra la función anónima, por [`worker := sess.ExprRecvBind(lookup)`](https://code.hybscloud.com/sess).
3. Añade el siguiente código al final de `lookup/reply.go`, fuera de las funciones existentes. El mapa contiene dos lecturas. Cuando `ok` es verdadero, el primer byte de la respuesta vale cero y el segundo contiene la lectura.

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

Detén el servidor anterior con Ctrl+C. En la terminal del servidor, inicia el servicio de consulta desde `echo`.

```sh
go run ./lookup -listen 127.0.0.1:9000
```

Ejecuta este comando en la terminal del cliente. `printf` interpreta las secuencias de escape octales `\007` y `\065` y envía dos bytes que en hexadecimal se escriben `07 35`. La opción `-N` de netcat de OpenBSD cierra el lado de escritura para que el servidor sepa que la clave está completa. `od` muestra la respuesta en hexadecimal. [Manual de netcat de OpenBSD](https://man.openbsd.org/nc#N)

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

Deberías ver `00 2a`. El primer byte, `00`, indica que la clave existe. El segundo, `2a`, representa 42 en hexadecimal.

El servidor termina después de una consulta. Para probar cada fila, vuelve a iniciarlo y cambia solo la segunda secuencia de escape octal (`\065`) del comando del cliente. Cada consulta usa una conexión nueva.

| Segunda secuencia de escape | Clave | Respuesta | Significado |
|---|---|---|---|
| `\065` | `07 35` | `00 2a` | La lectura es 42 (`2a` en hexadecimal). |
| `\066` | `07 36` | `00 00` | La lectura es cero. |
| `\067` | `07 37` | `01 00` | La clave no existe. |

### Cómo llega la lectura al cliente

El servicio ya está listo. Los tres fragmentos siguientes muestran cómo el código que ya tienes pasa del primer byte de `07 35` a la respuesta `00 2a`.

#### Reconocer la clave completa

Una lectura puede terminar tras el primer byte. Incluso después de recibir dos, el servidor necesita saber si llegará un tercero. `OnData` comunica los bytes recibidos y `OnEnd` indica el fin de la entrada. En [`reply.go`](examples/guarded-runtime/reply.go), [`tempo.Both`](https://code.hybscloud.com/tempo) pasa cada evento a dos observadores. Uno recuerda la clave y el otro registra si el cliente ha terminado de escribir. Así puedes simular la llegada de la solicitud en dos partes.

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07})
h = observeBytes(h, []byte{0x35})
h = h.Step(inputEvent{end: true})
```

Cada llamada a `Step` devuelve el estado siguiente. `h.Observe()` permite consultar ambas observaciones a la vez. En el siguiente ejemplo, `input.Left` contiene la clave y su longitud, y `input.Right` indica si la entrada ha terminado.

| Evento | Bytes de la clave recibidos | ¿Terminó la entrada? | Siguiente paso |
|---|---|---|---|
| Primera lectura | `07` | No | Esperar el segundo byte. |
| Segunda lectura | `07 35` | No | Esperar a EOF para confirmar la longitud. |
| Fin de entrada (EOF) | `07 35` | Sí | Consultar la lectura del sensor. |

Leer `07 35` en una sola llamada produce la misma observación que leer cada byte por separado. El servidor conserva la clave, su longitud y el indicador de EOF. El runtime puede liberar cada bloque de entrada en cuanto retorna `OnData`.

#### Preparar la respuesta una sola vez

En `wireReply.prepareReply`, `front` y `worker` son dos partes del mismo programa de Go que usan [sess](https://code.hybscloud.com/sess) para intercambiar valores localmente. `front` envía la clave y espera la respuesta. `worker` recibe la clave, llama a `lookup` y devuelve el resultado.

```go
input := h.Observe()
if !input.Right || input.Left.length != 2 {
	return nil
}
front := sess.ExprSendThen(input.Left.bytes, sess.ExprRecvBind(sess.ExprCloseDone[[2]byte]))
worker := sess.ExprRecvBind(lookup)
r.body, _ = sess.RunExpr(front, worker)
_, pending := takt.Step(kont.ExprPerform(r))
return pending
```

[`sess.RunExpr`](https://code.hybscloud.com/sess) ejecuta ese intercambio y guarda `00 2a` en `r.body`. El cliente sigue esperando. [`kont.ExprPerform(r)`](https://code.hybscloud.com/kont) describe la escritura en el socket y [`takt.Step`](https://code.hybscloud.com/takt) se detiene justo antes de ejecutarla. El servidor guarda ese paso en `pending`.

En el ejemplo de las mayúsculas, reanudaste el envío con un número de bytes. Aquí la escritura pendiente tiene el tipo [`*kont.Suspension[*urex.Receipt]`](https://code.hybscloud.com/kont). Se reanuda con un recibo cuando el runtime acepta la respuesta.

#### Comprobar el permiso en cada intento

La lectura ya está fijada, pero el permiso del cliente puede cambiar. Cada vez que el [bucle de eventos](examples/guarded-runtime/main.go) llama a `replyWriter.offer`, `policy.Local` consulta el permiso actual. Si el cliente aún tiene acceso, [`cove.CheckSuspensionExpr`](https://code.hybscloud.com/cove) asocia el permiso con la escritura pendiente en `view`. El escritor pasa de inmediato `view` a [`takt.AdvanceSuspension`](https://code.hybscloud.com/takt) en la misma goroutine.

```go
grant, live := policy.Local(w.endpoint)
if !live {
	return nil, pending, urex.ErrClosed
}
view, allowed := cove.CheckSuspensionExpr(*grant, pending, cove.ExprAtom(func(g bool) bool { return g }))
if !allowed {
	return nil, pending, nil
}
receipt, next, err := takt.AdvanceSuspension(w, view)
return receipt, next.Suspension, err
```

El escritor solicita un búfer con `ByteStream.Borrow`, copia la respuesta, sella el registro con `Commit` y lo pasa a `TrySend`. Cuando se acepta el registro, [takt](https://code.hybscloud.com/takt) reanuda el cálculo con el recibo. El servidor llama a `receipt.Observe()` durante el sondeo para comprobar el resultado y el número de bytes escritos.

Si el único búfer de salida está ocupado, `Borrow` devuelve [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox). El servidor conserva `pending` y vuelve a comprobar el permiso en el siguiente intento. Si sigue vigente, obtiene una nueva vista `view` de la misma escritura sin repetir la consulta.

Supongamos que la lectura sube de 42 a 43 durante la espera. Si el permiso sigue vigente, el cliente recibe `00 2a`, el valor original de 42. Si se revocó el permiso antes del siguiente intento, el servidor descarta la escritura pendiente y el cliente recibe EOF sin respuesta. [Cambios de permiso y reintentos](examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait)

### Comprobar dos veces el permiso de escritura

Puedes probar ambas decisiones sin iniciar el servidor. Crea `lookup/lookup_test.go` junto a `reply.go`. Declara `package main` e importa `"fmt"`, [`"code.hybscloud.com/tempo"`](https://code.hybscloud.com/tempo) y [`"code.hybscloud.com/cove"`](https://code.hybscloud.com/cove). Coloca este código dentro de `func Example()`.

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07, 0x35})
h = h.Step(inputEvent{end: true})

var r wireReply
pending := r.prepareReply(h)
defer pending.Discard()

allow := cove.ExprAtom(func(grant bool) bool { return grant })
for _, grant := range []bool{true, false} {
	_, ok := cove.CheckSuspensionExpr(grant, pending, allow)
	fmt.Printf("% x %t\n", r.body, ok)
}
// Output:
// 00 2a true
// 00 2a false
```

Desde `echo`, ejecuta `go test -run '^Example$' ./lookup`. La primera comprobación permite la escritura y la segunda la deniega. Ambas ven `00 2a`. Como la escritura queda pendiente, el ejemplo puede comprobar el permiso dos veces y descartar la operación una sola vez. En el servidor, cuando `TrySend` tiene éxito, el registro pasa al runtime. Revocar el permiso después ya no puede impedir esa escritura.

## Asignar jugadores a salas

El [servicio de salas](examples/match/README.md) muestra cómo crear una aplicación con estas API. Un jugador solicita una plaza en un grupo de salas. [`dispatch`](dispatch/example_test.go) asocia el código o la ruta de la solicitud con una acción. [`lobby`](lobby) elige una sala y registra la asignación.

Con [`lobby.NewWithPolicy`](lobby/example_test.go) eliges cómo asignar las plazas. Por ejemplo, puedes dar prioridad a la sala abierta con menos ocupantes.

Entrar en una sala puede cambiar quién ve a quién, aunque nadie se mueva. [`interest`](interest/examples/scene/README.md) calcula la vista de cada jugador. [Seguir una solicitud por dos bucles TCP](examples/lobbytcp/README.md) · [Comparar las vistas de los jugadores](examples/testdata/roomview/README.md)

### Una política de invitaciones

El primer jugador puede entrar libremente. Mientras haya alguien con plaza en cualquiera de las salas, los nuevos jugadores necesitan una invitación. En [`ExampleRequireEffects`](lobby/example_test.go), solo el jugador 9 tiene una.

| Jugador | Plazas ocupadas antes de la solicitud | Comprobación de la invitación | Salida del ejemplo |
|---|---|---|---|
| 7 | 0 | Se omite | `7 true` |
| 8 | 1 | Sin invitación | `8 false` |
| 9 | 1 | Con invitación | `9 true` |

Como el jugador 8 no obtuvo plaza, sigue habiendo una sola plaza ocupada cuando el jugador 9 solicita entrar.

`lobby.History` usa [tempo](https://code.hybscloud.com/tempo) para actualizar el recuento con cada cambio de plaza confirmado. Una expresión de [kont](https://code.hybscloud.com/kont) lee el recuento y pregunta por la invitación solo si ya hay alguien con plaza. El manejador recibe un [`cove.View`](https://code.hybscloud.com/cove) que asocia la consulta al candidato actual, lo que le permite comprobar el identificador del jugador.

### Reintentar una solicitud si se pierde la respuesta

Supongamos que la solicitud 1 usa el código `0x2101` y el servidor devuelve `PoolFull`. La respuesta se pierde y queda libre una plaza. El cliente puede repetir la solicitud 1 con la ruta equivalente `/match/fill`. Si el jugador sigue autorizado y la sesión es la misma, recibe la decisión original, `PoolFull`. Una nueva solicitud con el número de secuencia 2 puede obtener la plaza. [Identidad de la solicitud](examples/match/README.md#retry-under-another-name)

## Búferes y reintentos

El búfer de entrada de `HandleData` solo es válido mientras se ejecuta el callback. Para escrituras TCP no vacías, `Runtime.Send` copia los bytes que acepta, así que puedes reutilizar tu propio búfer de envío en cuanto termine la llamada.

Usa `HandleWritten` para contar los bytes escritos localmente. Si necesitas saber cuándo ha procesado el mensaje el destinatario, pídele que envíe una confirmación al terminar.

La señal `ErrWouldBlock` de [iox](https://code.hybscloud.com/iox) indica que la operación debe esperar. Para saber a quién le toca reintentarla, comprueba si la llamada ya aceptó los bytes.

| Llamada | Resultado | Siguiente paso |
|---|---|---|
| `Runtime.Send` | `nil` | El runtime ha puesto la escritura en cola o la ha enviado al núcleo. `HandleWritten` te avisa cuando termine. |
| `Runtime.Send` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | El runtime ya ha aceptado los bytes. Deja que `Poll` reintente el envío al núcleo mientras la conexión siga abierta. Si vuelves a enviar los datos, podrías duplicar la escritura. |
| `Runtime.Send` | `ErrSendQueueFull` | El runtime ha rechazado los datos antes de copiarlos. Si caben en `MaxPendingSendBytes`, reintenta tras `HandleWritten` en esa conexión y comprueba el resultado. Divide los envíos de mayor tamaño. |
| `ByteStream.Borrow` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | Aún no has obtenido un búfer de escritura. Conserva los datos y vuelve a solicitarlo cuando haya espacio. |

El manejador de eco integrado notifica `ErrSendQueueFull` a `HandleError` y descarta ese bloque. Para volver a intentarlo en tu propio manejador, guarda una copia de tamaño limitado antes de que termine `HandleData`.

Con `ByteStream` o `Framed`, obtén un búfer con `Borrow`, llénalo y llama a `Commit` para sellar un `Record`. Si `TrySend` falla, el registro sigue a tu cargo. Puedes reintentar el envío cuando proceda o liberarlo con `Record.Return`.

Cuando `TrySend` tiene éxito, el runtime se hace cargo del registro y devuelve un `Receipt`. Llama a `Observe` en cada vuelta del bucle. Cuando `Done` y `Released` sean verdaderos, comprueba el resultado final (`Err`) y el número de bytes de carga útil escritos (`Written`). Llama a `Receipt.Return` incluso si falló la escritura. [Recibos de envío](docs/native.md#output) · [Reintentar una escritura](agents/skills/retry-a-write.md)

## Requisitos de plataforma

Las arquitecturas compatibles son amd64, arm64, riscv64 y loong64. La compilación predeterminada para arm64 requiere FEAT_LSE2. Para producción y pruebas de rendimiento, usa el compilador de Go con intrínsecos de `atomix`, que inserta las operaciones atómicas en el punto de llamada. [Versiones del compilador](https://github.com/hayabusa-cloud/go/releases)

De forma predeterminada, cada anillo registra 64 MiB de búferes. El límite de memoria bloqueable (`RLIMIT_MEMLOCK`) debe cubrir los búferes y las colas del núcleo de todos los anillos que uses a la vez con la misma cuenta. [Ejemplos de configuración y pruebas de rendimiento](docs/performance.md#locked-memory)

El proyecto se inspira en [sox](https://code.hybscloud.com/sox).

## Licencia

[Licencia MIT](LICENSE).

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
