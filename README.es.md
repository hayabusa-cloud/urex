# urex

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/urex.svg)](https://pkg.go.dev/code.hybscloud.com/urex)
[![Benchmarks](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/urex/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/urex)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

E/S asíncrona de red y archivos en Go para Linux.

[English](README.md) | [简体中文](README.zh-CN.md) | **Español** | [日本語](README.ja.md) | [Français](README.fr.md)

## Descripción general

`urex` es un entorno de ejecución para Go que utiliza la interfaz `io_uring` de Linux para realizar operaciones de E/S asíncronas con TCP, UDP y archivos.

Con `Runtime`, una sola goroutine puede atender muchas conexiones. El bucle de eventos envía las operaciones de E/S al kernel y llama a tus manejadores a medida que se completan.

Con la API de TCP predeterminada, puedes procesar los eventos directamente o describir el protocolo como una secuencia de lecturas y escrituras en una conexión. [`EffHandler`](#de-un-callback-a-un-protocolo) reanuda el protocolo cuando llegan datos o se completa una escritura. Mientras tanto, el bucle atiende a otras conexiones. Si proporcionas los resultados por tu cuenta, puedes [probar el mismo protocolo sin un socket](#probar-el-protocolo-sin-un-socket).

Para gestionar directamente los búferes que envías por TCP, elige `ByteStream` o `Framed`. Cuando `TrySend` acepta un registro, el runtime se hace cargo de él y devuelve un [recibo](#búferes-y-reintentos). El recibo indica por separado el resultado local de la escritura y si se ha liberado el búfer. Al cerrar el servicio, una escritura puede fallar mientras el kernel aún usa el búfer.

Si gestionas directamente la E/S de sockets o archivos, [`Backend`](#elegir-una-api-de-es) te devuelve un token por cada solicitud aceptada para que puedas asociarla con su resultado.

[Servidor de eco TCP](#un-servidor-de-eco-tcp) · [Servicio de consulta](#ejecutar-el-servicio-de-consulta) · [Paquetes UDP](#mensajes-tcp-y-paquetes-udp) · [Lectura de archivos](#leer-un-archivo) · [Ejemplos por tarea](examples/README.md)

## Instalación

Los ejemplos requieren Go 1.27 o posterior y Linux 6.18 o posterior con `io_uring` habilitado. Comprueba la arquitectura y el límite de memoria bloqueable en los [requisitos de plataforma](#requisitos-de-plataforma).

Abre dos terminales en la misma máquina. En la terminal del servidor, crea el módulo `echo`.

```sh
mkdir echo
cd echo
export GOWORK=off
go mod init example.com/echo
go get code.hybscloud.com/urex
```

## Un servidor de eco TCP

En `echo`, guarda el [ejemplo completo](examples/echo/README.md#run-the-server) como `main.go`. Este fragmento muestra cómo se inicia y se detiene el servidor de eco.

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

`main` pasa un contexto a `serve` para que puedas detener el servidor con Ctrl+C. Dentro de `serve`, `NewEchoHandler(nil)` crea el manejador de eco y `ListenAndServe` ejecuta el bucle de eventos.

En la **terminal del servidor**, ejecuta el programa desde `echo`. El servidor escucha en el puerto `9000` de la dirección local `127.0.0.1` y espera conexiones sin imprimir nada.

```sh
go run .
```

En la **terminal del cliente**, conéctate con netcat de OpenBSD (`nc`).

```sh
nc 127.0.0.1 9000
```

Escribe `hello` y pulsa Intro. La mayoría de las terminales muestran `hello` dos veces, primero como entrada y luego como respuesta del servidor.

Deja el primer cliente conectado. En una tercera terminal, ejecuta el mismo comando `nc`, escribe `world` y pulsa Intro. Solo el segundo cliente recibe `world`. Pulsa Ctrl+C en la terminal del servidor para cerrar ambas conexiones. Si algún cliente sigue esperando datos, pulsa Ctrl+C también en su terminal.

### Cómo atiende el servidor una conexión

1. Cuando se conecta un cliente, el runtime acepta el socket y llama a `HandleAccept` con un valor `Conn` que identifica la conexión.
2. Cuando llegan datos, `HandleData` recibe ese mismo `Conn` y un segmento de bytes válido solo durante el callback. El manejador de eco pide al runtime que envíe una copia al cliente por la misma conexión.
3. Al completarse la escritura local, el runtime llama a `HandleWritten` con la conexión y el número de bytes escritos. El cliente puede seguir enviando datos por la misma conexión.

El bucle de eventos atiende a ambos clientes en la misma goroutine. Procura que cada [callback](handler.go) sea breve y no bloquee el bucle para que los demás clientes puedan seguir trabajando.

## De bytes a mensajes

Una línea puede llegar en varias lecturas TCP. Por ejemplo, `HandleData` puede recibir `"he"` y luego `"llo\n"`. Para contar líneas, busca el salto de línea (`\n`) que envías al pulsar Intro.

Añade *middleware* para reunir los bytes en líneas completas antes de pasarlos al manejador. En `main.go`, añade `"fmt"` a las importaciones. Conserva `main` y sustituye solo el cuerpo de `serve`.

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

`urex.Apply` coloca `splitLines` antes de `ServeMux`. Cada vez que `LineBoundary` detecta un salto de línea, el multiplexor pasa la línea completa a los manejadores en el orden en que los registraste. Primero se incrementa el contador y luego el manejador de eco devuelve la línea con el salto de línea incluido.

La segunda lectura completa `hello` y entrega una línea en blanco. El decodificador conserva `"by"` hasta que la siguiente lectura completa `bye`.

| Bytes de esta lectura | Líneas entregadas al multiplexor | Total de líneas |
|---|---|---|
| `"he"` | Ninguna todavía | 0 |
| `"llo\n\nby"` | `"hello\n"` y `"\n"` | 2 |
| `"e\n"` | `"bye\n"` | 3 |

Reinicia el servidor con `go run .` y conéctate con `nc 127.0.0.1 9000`. Envía `hello`, una línea en blanco y `bye`. Tras las tres respuestas, pulsa Ctrl+C en la terminal del servidor para ver `lines=3`. [Servidor con contador](docs/middleware/README.md#count-and-echo-lines) · [Formatos de mensajes](docs/middleware/README.md#matching-the-wire-format)

## De un callback a un protocolo

Con el decodificador de líneas instalado, el manejador puede tratar cada línea como una solicitud. Este *protocolo* convierte `hello` en `HELLO`, envía la respuesta y espera a que termine la escritura local antes de procesar la siguiente línea.

En `main.go`, quita `"fmt"` si lo añadiste para el contador. Importa `"bytes"` y [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont). Vuelve a sustituir el cuerpo de `serve`.

```go
upper := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.EffRequestReplyProtocol(conn, bytes.ToUpper)
})
splitLines := urex.MessageBoundaryMiddleware(urex.LineBoundary())
handler := urex.Apply(upper, splitLines)
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
```

Reinicia el servidor con `go run .` y conéctate con `nc 127.0.0.1 9000`. Envía `hello` y `bye` en líneas separadas. El servidor responde `HELLO` y `BYE` y mantiene la conexión abierta. Pulsa Ctrl+C para detenerlo.

La función que pasas a `NewEffHandler` se ejecuta una vez por conexión aceptada. Devuelve un [`kont.Eff`](https://code.hybscloud.com/kont) que describe el protocolo de la conexión `conn`.

`EffRequestReplyProtocol` llama a `bytes.ToUpper` una vez por línea. Para personalizar la respuesta, pasa tu propia función de tipo `func([]byte) []byte`. Devuelve una respuesta no vacía para continuar o `nil` para cerrar la conexión. [Ejemplo de solicitud y respuesta](examples/request-reply/README.md)

Una sola lectura puede devolver las dos líneas juntas, `"hello\nbye\n"`. Mientras el protocolo espera a que termine la escritura local de `"HELLO\n"`, `EffHandler` guarda una copia de la segunda línea en la cola. Cuando `HandleWritten` reanuda el protocolo, la siguiente recepción puede usar esa copia de inmediato. [Entrada en cola](effhandler_internal_test.go)

### Probar el protocolo sin un socket

En la conexión `1`, proporciona `"hello\n"` como resultado de la lectura y examina la respuesta propuesta. Después, indica que se han escrito los seis bytes, incluido el salto de línea.

[`kont.Reify`](https://code.hybscloud.com/kont) convierte el protocolo en una expresión que puedes ejecutar paso a paso. [`kont.StepExpr`](https://code.hybscloud.com/kont) avanza hasta la primera recepción. El resultado, `recv`, es una *suspensión*. Guarda la operación pendiente y el código que se ejecutará cuando proporciones el resultado.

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

Cada llamada a `Resume` proporciona un resultado y hace avanzar el protocolo hasta la siguiente operación. Examina la escritura propuesta con `send.Op()` y comprueba después el tipo de operación que sigue a la escritura.

| Llamada | Siguiente paso del protocolo | Salida esperada |
|---|---|---|
| `recv.Resume([]byte("hello\n"))` | Prepara la respuesta en mayúsculas. | `"HELLO\n"` |
| `send.Resume(len(reply))` | Espera la línea siguiente. | `urex.RecvDataOp` |

Cada suspensión se puede reanudar una sola vez. En esta prueba, cada llamada a `Resume` devuelve una nueva suspensión. La prueba termina tras la primera respuesta, así que `next.Discard()` descarta la recepción pendiente. [Pruebas del protocolo](protocol_test.go)

### Un intercambio por conexión

Este protocolo devuelve el primer bloque de bytes que lee y cierra la conexión al terminar la escritura. Sin el decodificador de líneas, el bloque puede contener solo parte de una línea.

Conserva la importación de [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) en `main.go` y quita `"bytes"` si lo añadiste para convertir el texto a mayúsculas. Sustituye el cuerpo de `serve` por este código.

```go
echo := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.RecvBind(conn, func(data []byte) kont.Eff[struct{}] {
		return urex.SendThen(conn, data, urex.PerformClose(conn))
	})
})
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

`RecvBind` pasa el primer bloque de bytes a la función. `SendThen` espera a que termine la escritura local antes de ejecutar `PerformClose`.

Reinicia el servidor con `go run .`. En la terminal del cliente, envía un byte con netcat de OpenBSD.

```sh
printf 'x' | nc 127.0.0.1 9000 | wc -c
```

`printf` envía `x` sin salto de línea. El servidor devuelve el byte y cierra la conexión, así que `wc -c` muestra `1`. Repite el comando para abrir otra conexión. [Devolver un bloque y cerrar](examples/effect-protocol/README.md)

Para ver cómo se describen ambos lados de un intercambio, consulta [Cliente y servidor](examples/client-dual/README.md) y [Sesiones locales](examples/session-workflow/README.md).

## Responder al terminar la entrada

El [servidor TCP con control de permisos](examples/guarded-runtime/README.md#follow-one-reply) espera exactamente dos bytes seguidos del fin de la entrada (EOF). El cliente envía `07 35` en hexadecimal, cierra solo el lado de escritura y sigue leyendo.

`ByteStream` entrega los datos y señala el EOF por separado. Una vez que el EOF confirma la longitud, el servidor invierte los bits del segundo byte y responde con `07 ca`.

Usa ahora esos dos bytes como clave de un sensor. Para `07 35`, la consulta devuelve una lectura de 42. El servidor antepone un byte de estado a la lectura para que el cliente pueda distinguir un valor cero de una clave desconocida.

### Ejecutar el servicio de consulta

1. Crea el directorio `lookup` dentro de `echo` y copia allí los archivos [`main.go`](examples/guarded-runtime/main.go) y [`reply.go`](examples/guarded-runtime/reply.go) del servidor con control de permisos.
2. En `lookup/reply.go`, busca `prepareReply`. Sustituye toda la asignación, desde `worker :=` hasta el `})` que cierra la función anónima, por [`worker := sess.ExprRecvBind(lookup)`](https://code.hybscloud.com/sess).
3. Añade este código al final de `lookup/reply.go`. Si `ok` es verdadero, la respuesta contiene un byte de estado igual a cero seguido de la lectura.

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

Detén el servidor anterior con Ctrl+C. En la terminal del servidor, inicia el servicio de consulta desde `echo`. Envía la consulta antes de que transcurra un minuto desde el inicio.

```sh
go run ./lookup -listen 127.0.0.1:9000
```

En la terminal del cliente, envía la clave con `printf`. Las secuencias de escape octales `\007` y `\065` producen los bytes `07 35` en hexadecimal. La opción `-N` de netcat de OpenBSD cierra el lado de escritura al terminar la entrada y `od` muestra la respuesta en hexadecimal. [Manual de netcat de OpenBSD](https://man.openbsd.org/nc#N)

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

En la respuesta `00 2a`, `00` indica que la clave existe y `2a` representa el valor 42 en hexadecimal.

El servidor termina después de una consulta. Para probar otra clave, reinícialo y cambia la segunda secuencia de escape octal (`\065`) del comando del cliente.

| Segunda secuencia de escape | Clave | Respuesta | Significado |
|---|---|---|---|
| `\065` | `07 35` | `00 2a` | La lectura es 42 (`2a` en hexadecimal). |
| `\066` | `07 36` | `00 00` | La lectura es cero. |
| `\067` | `07 37` | `01 00` | La clave no existe. |

### Cómo llega la lectura al cliente

Estos fragmentos muestran cómo se obtiene la respuesta `00 2a` a partir de la clave `07 35`. No hace falta modificar el código.

#### Reconocer la clave completa

`OnData` puede entregar la clave por partes. Incluso después de recibir dos bytes, aún podría llegar un tercero. Solo `OnEnd` confirma la longitud final.

En [`reply.go`](examples/guarded-runtime/reply.go), [`tempo.Both`](https://code.hybscloud.com/tempo) pasa cada evento a dos observadores. Uno registra la clave y su longitud. El otro indica si ha terminado la entrada. En este ejemplo, los dos bytes llegan en lecturas separadas.

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07})
h = observeBytes(h, []byte{0x35})
h = h.Step(inputEvent{end: true})
```

`Step` devuelve el estado siguiente. En el resultado de `h.Observe()`, `input.Left` contiene la clave y su longitud, y `input.Right` indica si se ha recibido EOF.

| Evento | Bytes de la clave recibidos | ¿Terminó la entrada? | Siguiente paso |
|---|---|---|---|
| Primera lectura | `07` | No | Esperar el segundo byte. |
| Segunda lectura | `07 35` | No | Esperar a EOF para confirmar la longitud. |
| Fin de entrada (EOF) | `07 35` | Sí | Consultar la lectura del sensor. |

El servidor llega al mismo estado tanto si recibe `07 35` en una lectura como si lo recibe en dos. Solo conserva la clave, su longitud y el indicador de EOF, así que el runtime puede liberar cada bloque de entrada en cuanto retorna `OnData`.

#### Preparar la respuesta una sola vez

`wireReply.prepareReply` usa [sess](https://code.hybscloud.com/sess) para conectar dos roles locales. `front` envía la clave a `worker`, que llama a `lookup` y devuelve el resultado.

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

[`sess.RunExpr`](https://code.hybscloud.com/sess) ejecuta el intercambio local y guarda `00 2a` en `r.body`. Queda enviar la respuesta al cliente. [`kont.ExprPerform(r)`](https://code.hybscloud.com/kont) describe la escritura en el socket y [`takt.Step`](https://code.hybscloud.com/takt) suspende la ejecución justo antes de escribir. El servidor guarda la suspensión en `pending`.

En el ejemplo de las mayúsculas, el envío se reanudaba con el número de bytes escritos al terminar la escritura local. Aquí la suspensión es de tipo [`*kont.Suspension[*urex.Receipt]`](https://code.hybscloud.com/kont). Se reanuda con un recibo en cuanto el runtime acepta la respuesta. A partir de ahí, el recibo permite seguir el progreso de la escritura.

#### Comprobar el permiso en cada intento

La respuesta ya está preparada, pero el permiso del cliente todavía puede cambiar. Cada vez que el [bucle de eventos](examples/guarded-runtime/main.go) llama a `replyWriter.offer`, `policy.Local` consulta el permiso actual. [`step.Observe`](https://pkg.go.dev/code.hybscloud.com/cove/step#Observe) lo asocia con la escritura pendiente en una nueva vista `view`. Si `view.PendingIf` confirma el acceso, el escritor pasa de inmediato `view` a [`takt.AdvanceSuspension`](https://code.hybscloud.com/takt) en la misma goroutine.

```go
grant, live := policy.Local(w.endpoint)
if !live {
	return nil, pending, urex.ErrClosed
}
view := step.Observe(*grant, pending)
if !view.PendingIf(func(g bool) bool { return g }) {
	return nil, pending, nil
}
receipt, next, err := takt.AdvanceSuspension(w, view)
return receipt, next.Suspension, err
```

El escritor obtiene un búfer con `ByteStream.Borrow`, copia la respuesta, sella el registro con `Commit` y lo pasa a `TrySend`. Cuando el runtime lo acepta, [takt](https://code.hybscloud.com/takt) reanuda la ejecución con el recibo. Al sondear, el servidor llama a `receipt.Observe()` para consultar el resultado y el número de bytes escritos.

En el ejemplo anterior, el servidor tiene permiso para enviar la respuesta y su único búfer de salida está libre. Las [pruebas del servidor](examples/guarded-runtime/reply_test.go) también cubren el caso en que el búfer está ocupado. En ese caso, `Borrow` devuelve [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) y el servidor conserva `pending`. Al reintentar el envío, crea una nueva vista `view` para comprobar el permiso sin repetir la consulta.

El ejemplo usa lecturas fijas. Con un sensor en tiempo real, la lectura podría pasar de 42 a 43 durante la espera. Si el reintento tiene éxito, el servidor sigue enviando `00 2a`, la lectura original de 42. Si se revocó el permiso antes del reintento, el servidor descarta la escritura pendiente y el cliente recibe un EOF sin respuesta. [Cambios de permiso y reintentos](examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait)

### Comprobar dos veces el permiso de escritura

Puedes probar ambas decisiones sin iniciar el servidor. Crea `lookup/lookup_test.go` junto a `reply.go`. Declara `package main` e importa `"fmt"`, [`"code.hybscloud.com/tempo"`](https://code.hybscloud.com/tempo) y [`"code.hybscloud.com/cove/step"`](https://pkg.go.dev/code.hybscloud.com/cove/step). Coloca este código dentro de `func Example()`.

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07, 0x35})
h = h.Step(inputEvent{end: true})

var r wireReply
pending := r.prepareReply(h)
defer pending.Discard()

allow := func(grant bool) bool { return grant }
for _, grant := range []bool{true, false} {
	ok := step.Observe(grant, pending).PendingIf(allow)
	fmt.Printf("% x %t\n", r.body, ok)
}
// Output:
// 00 2a true
// 00 2a false
```

Desde `echo`, ejecuta `go test -run '^Example$' ./lookup`. Las dos comprobaciones ven la misma respuesta, `00 2a`. La primera autoriza la escritura y la segunda la deniega. La escritura sigue pendiente tras cada comprobación, así que la prueba puede comprobar el permiso dos veces y descartar la escritura una sola vez.

Una vez que `TrySend` tiene éxito, un cambio de permiso ya no puede anular el envío. El servidor sigue consultando el estado hasta que puede devolver el recibo, incluso si vence el plazo de un minuto.

## Búferes y reintentos

En el servidor de eco, el búfer de entrada solo es válido durante el callback `HandleData`. `Runtime.Send` copia los bytes que acepta, así que puedes reutilizar el búfer de envío en cuanto termine la llamada.

`HandleWritten` indica cuántos bytes se han escrito localmente. Si necesitas saber cuándo ha procesado el mensaje el otro extremo, pídele que envíe una confirmación al terminar.

Tanto `Runtime.Send` como `ByteStream.Borrow` pueden devolver `ErrWouldBlock` de [iox](https://code.hybscloud.com/iox). A quién le corresponde reintentar la operación depende de si el runtime ya ha aceptado los bytes.

| Llamada | Resultado | Siguiente paso |
|---|---|---|
| `Runtime.Send` | `nil` | El runtime ha puesto la escritura en cola o la ha enviado al núcleo. `HandleWritten` te avisa cuando termine. |
| `Runtime.Send` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | El runtime ya ha aceptado los bytes. Deja que `Poll` reintente el envío al núcleo mientras la conexión siga abierta. Si vuelves a enviar los datos, podrías duplicar la escritura. |
| `Runtime.Send` | `ErrSendQueueFull` | El runtime ha rechazado los datos antes de copiarlos. Si caben en `MaxPendingSendBytes`, vuelve a intentarlo tras `HandleWritten` en esa conexión y comprueba el resultado. Divide los envíos de mayor tamaño solo si el protocolo lo permite. |
| `ByteStream.Borrow` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | Aún no has obtenido un búfer de escritura. Conserva los datos y vuelve a solicitarlo cuando haya espacio. |

Si se llena la cola de envío del servidor de eco, el manejador integrado llama a `HandleError` con `ErrSendQueueFull` antes de que termine `HandleData`. El ejemplo deja `HandleError` vacío, por lo que se descarta el bloque sin aviso. Para reintentar el envío en tu propio manejador, guarda una copia de tamaño limitado antes de devolver el control.

El servicio de consulta usa `ByteStream`. Tanto con `ByteStream` como con `Framed`, `Runtime.Send` devuelve `ErrFramedOnly`. Para enviar un registro, obtén un búfer con `Borrow`, llénalo y llama a `Commit` para sellar un `Record`. Pasa el registro a `TrySend`. Si la llamada falla, el registro sigue a tu cargo. Puedes reintentar el envío cuando proceda o liberarlo con `Record.Return`.

Cuando `TrySend` tiene éxito, el runtime se hace cargo del registro y devuelve un `Receipt`. Llama a `Observe` en cada vuelta del bucle. Cuando `Done` es verdadero, `Err` ya es definitivo. El número de bytes de carga útil escritos (`Written`) aún puede aumentar hasta que `Released` confirme que el runtime ha dejado de usar el búfer. Cuando ambos indicadores sean verdaderos, comprueba el resultado y llama una sola vez a `Receipt.Return` para liberar la posición del registro, incluso si la escritura falló. [Recibos de envío](docs/native.md#output) · [Reintentar una escritura](agents/skills/retry-a-write.md)

## Asignar jugadores a salas

Aunque la escritura local se complete con éxito, puede que el cliente nunca reciba la respuesta. En el [servicio de salas](examples/match/README.md), [`dispatch`](dispatch/example_test.go) asocia el código o la ruta de la solicitud con una acción. [`lobby`](lobby) intenta asignar una plaza al jugador y guarda la decisión, incluso si se le deniega la plaza. Si un jugador repite la última solicitud en la misma sesión activa y el servidor autoriza el reintento, recibe la decisión original.

Usa [`lobby.NewWithPolicy`](lobby/example_test.go) para dar prioridad a la sala abierta con menos ocupantes o elegir otra política de asignación.

Entrar en una sala puede cambiar quién ve a quién, aunque nadie se mueva. [`interest`](interest/examples/scene/README.md) calcula la vista de cada jugador. [Seguir una solicitud por dos bucles TCP](examples/lobbytcp/README.md) · [Comparar las vistas de los jugadores](examples/roomview/README.md)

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

Supongamos que un jugador solicita una plaza con el número de secuencia 1 y el código `0x2101`. El servidor devuelve `PoolFull`, pero la respuesta se pierde. Después queda libre una plaza. El cliente repite su última solicitud en la misma sesión activa con la ruta equivalente `/match/fill`. Si el jugador sigue autorizado, el servidor devuelve la decisión original, `PoolFull`. Una nueva solicitud con el número de secuencia 2 puede obtener la plaza. [Identidad de la solicitud](examples/match/README.md#retry-under-another-name)

<a name="design-principles"></a>

## Elegir una API de E/S

El servidor de eco usa `ListenAndServe` para ejecutar el bucle de `Runtime`. El servicio de consulta llama directamente a `Poll`. Ambos siguen el [patrón Proactor](https://www.dre.vanderbilt.edu/~schmidt/PDF/Proactor.pdf). Envías una operación y procesas su resultado más tarde. Ese resultado se denomina *evento de finalización*.

| API | Uso en la aplicación |
|---|---|
| [`Runtime`](agents/surfaces/runtime.md) | Atiende conexiones, paquetes y temporizadores mediante callbacks. El runtime gestiona los sockets que acepta. |
| [`Backend`](agents/surfaces/backend.md) | Envía operaciones individuales, como la lectura de un archivo, y asocia cada resultado con su solicitud mediante un token. |
| [`LoopBackend`](agents/surfaces/loop-backend.md) | Deja que un [`takt.Loop`](https://code.hybscloud.com/takt) reanude un cálculo suspendido al completarse la operación de E/S. [Ejemplo de ejecución](examples/runner/README.md) |
| [`StreamBackend`](agents/surfaces/stream.md) | Suscríbete una vez para recibir una serie de eventos, como las sucesivas conexiones que llegan a un socket en escucha. |

### Controlar el bucle de eventos

Para configurar el bucle, crea un runtime con `NewRuntime`, añade un punto de escucha con `Listen` y llama a `Run`. En un cliente TCP, inicia la conexión con `Connect` y envía la primera solicitud desde `HandleConnect`. Con la API predeterminada de manejadores TCP, puedes usar `RegisterTimer` para activar `HandleTicked` periódicamente, por ejemplo para informar del número de solicitudes.

Si tu aplicación ya tiene un bucle de eventos, llama a `Start` una vez y a `Poll` en cada iteración. Si no hay actividad y `Poll` devuelve [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox), realiza otra tarea o espera antes de volver a sondear. Al terminar, llama a `Shutdown` desde la misma goroutine. Si devuelve `ErrDrainTimeout`, vuelve a llamar a `Shutdown` más tarde desde esa misma goroutine. [Sondeo manual](examples/discard/README.md) · [Políticas de conexión](docs/policy.md)

### Mensajes TCP y paquetes UDP

El servicio de consulta usa `ByteStream` porque su protocolo define el formato de los datos. Para mensajes con prefijo de longitud, usa `Framed`. Antepone a cada carga útil su longitud en el formato de `framer.BinaryStream` para que el receptor identifique los límites de cada mensaje. Ambas API permiten responder después de que el cliente termine de escribir. [Intercambio de tramas](examples/native-framed/README.md) · [Flujos de bytes](docs/transports.md#raw-streams)

UDP conserva los límites entre datagramas, así que un sensor puede enviar una lectura por datagrama. En `DatagramOptions.OnPacket`, el argumento `view` es un `PacketView` prestado. Comprueba `view.Info().Truncated` antes de interpretar `view.Bytes()` como una lectura completa. `view.Info().Peer` indica la dirección del remitente. Para conservar el datagrama, llama a `Retain` dentro del callback y devuelve el préstamo con `Return` cuando termines.

Crea el manejador de paquetes con `NewDatagrams` e instala su `Middleware()` antes de construir el runtime. A continuación, pasa a `BindFD` el descriptor de archivo de un socket UDP ya vinculado a una dirección. Si la llamada tiene éxito, el runtime se hace cargo del socket. Si falla, el descriptor sigue a tu cargo. [Configuración de UDP](docs/transports.md#addressed-datagrams) · [Intercambio de paquetes](examples/README.md#observe-packet-boundaries)

### Leer un archivo

Para leer un archivo, puedes enviar la operación directamente con `Backend`. Supongamos que estás recorriendo un archivo y de vez en cuando necesitas consultar datos más adelante. Leer en un desplazamiento explícito mantiene intacta la posición del recorrido.

Empieza al principio de un archivo que contenga `abcdefghijklmnop`. Envía una operación `ReadOp` a la vez con un búfer de cuatro bytes. Un `Offset` de `-1` lee desde la posición actual y la adelanta. Los demás desplazamientos válidos cuentan los bytes desde cero al principio del archivo. En la tercera lectura, adelántate hasta la `m` en la posición `12`. La siguiente lectura secuencial sigue empezando en la `i`.

| `Offset` | Bytes leídos | Siguiente posición de la lectura secuencial |
|---|---|---|
| `-1` | `abcd` | 4 |
| `-1` | `efgh` | 8 |
| `12` | `mnop` | 8 |
| `-1` | `ijkl` | 12 |

Guarda el token que devuelve `Backend.Submit` cuando acepta la operación. Pasa un segmento no vacío a `Backend.Poll(completions)`. Si no hay actividad, el sondeo devuelve `(0, nil)`. Si devuelve `(n, nil)`, usa cada `Completion.Token` de `completions[:n]` para identificar la solicitud correspondiente antes de enviar más operaciones. Una operación nueva puede reutilizar cualquier token de ese lote.

Mantén el archivo abierto y deja el búfer intacto hasta que termine la lectura. Comprueba el campo `Err` del resultado antes de usar `Value.Res` como número de bytes leídos. [Ejemplos con archivos](operation_test.go) · [Ciclo de vida de los recursos](agents/INDEX.md)

## Requisitos de plataforma

Las arquitecturas compatibles son amd64, arm64, riscv64 y loong64. La compilación predeterminada para arm64 requiere FEAT_LSE2. Para producción y pruebas de rendimiento, usa el compilador de Go con intrínsecos de `atomix`, que inserta las operaciones atómicas en el punto de llamada. [Versiones del compilador](https://github.com/hayabusa-cloud/go/releases)

De forma predeterminada, cada anillo registra 64 MiB de búferes. El límite de memoria bloqueable (`RLIMIT_MEMLOCK`) debe cubrir los búferes y las colas del núcleo de todos los anillos que uses a la vez con la misma cuenta. [Ejemplos de configuración y pruebas de rendimiento](docs/performance.md#locked-memory)

El proyecto se inspira en [sox](https://code.hybscloud.com/sox).

## Licencia

[Licencia MIT](LICENSE).

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
