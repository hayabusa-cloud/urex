# urex

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/urex.svg)](https://pkg.go.dev/code.hybscloud.com/urex)
[![Benchmarks](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/urex/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/urex)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

E/S asynchrones sur les réseaux et les fichiers en Go sous Linux.

[English](README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md) | [日本語](README.ja.md) | **Français**

## Vue d’ensemble

`urex` est un moteur d’exécution pour Go qui utilise l’interface `io_uring` de Linux pour les E/S asynchrones sur les connexions TCP, les sockets UDP et les fichiers.

Avec `Runtime`, une seule goroutine peut gérer de nombreuses connexions. La boucle d’événements soumet les opérations d’E/S au noyau et appelle vos gestionnaires à mesure que les opérations se terminent.

Avec l’API TCP par défaut, vous pouvez traiter chaque événement directement ou décrire un protocole comme une suite de lectures et d’écritures sur une connexion. [`EffHandler`](#dune-fonction-de-rappel-à-un-protocole) reprend l’exécution du protocole lorsque des données arrivent ou qu’une écriture se termine. Entre-temps, la boucle traite les autres connexions. Vous pouvez [tester le même protocole sans socket](#essayer-le-protocole-sans-socket) en fournissant vous-même les résultats.

Pour gérer directement les tampons d’envoi TCP, choisissez `ByteStream` ou `Framed`. Quand `TrySend` accepte un enregistrement, le moteur d’exécution en prend possession et renvoie un [reçu](#tampons-et-reprises-denvoi). Ce reçu indique séparément le résultat local de l’écriture et la libération du tampon. Lors de l’arrêt du service, une écriture peut échouer alors que le noyau utilise encore le tampon.

Si vous pilotez directement les E/S sur les sockets ou les fichiers, [`Backend`](#choisir-une-api-des) vous fournit un jeton pour chaque requête acceptée afin de l’associer à son résultat.

[Serveur d’écho TCP](#un-serveur-décho-tcp) · [Service de recherche](#lancer-le-service-de-recherche) · [Paquets UDP](#messages-tcp-et-paquets-udp) · [Lecture de fichiers](#lire-un-fichier) · [Exemples par tâche](examples/README.md)

## Installation

Ces exemples nécessitent Go 1.27 ou ultérieur et Linux 6.18 ou ultérieur avec `io_uring` activé. Consultez les [plateformes prises en charge](#plateformes-prises-en-charge) pour vérifier votre architecture et la limite de mémoire verrouillable.

Ouvrez deux terminaux sur la même machine. Dans celui du serveur, créez le module `echo`.

```sh
mkdir echo
cd echo
export GOWORK=off
go mod init example.com/echo
go get code.hybscloud.com/urex
```

## Un serveur d’écho TCP

Dans `echo`, enregistrez l’[exemple complet](examples/echo/README.md#run-the-server) sous le nom `main.go`. Cet extrait montre comment le serveur d’écho démarre et s’arrête.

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

`main` transmet un contexte à `serve` pour que vous puissiez arrêter le serveur avec Ctrl+C. Dans `serve`, `NewEchoHandler(nil)` crée le gestionnaire d’écho et `ListenAndServe` exécute la boucle d’événements.

Dans le **terminal du serveur**, lancez le programme depuis `echo`. Le serveur écoute sur le port `9000` de l’adresse locale `127.0.0.1` et attend les connexions sans rien afficher.

```sh
go run .
```

Dans le **terminal du client**, connectez-vous avec la version OpenBSD de netcat (`nc`).

```sh
nc 127.0.0.1 9000
```

Tapez `hello` et appuyez sur Entrée. La plupart des terminaux affichent `hello` deux fois, d’abord votre saisie puis la réponse du serveur.

Laissez le premier client connecté. Dans un troisième terminal, exécutez la même commande `nc`, tapez `world` et appuyez sur Entrée. Seul le deuxième client reçoit `world` en retour. Appuyez sur Ctrl+C dans le terminal du serveur pour fermer les deux connexions. Si un client attend encore une saisie, appuyez aussi sur Ctrl+C dans son terminal.

### Comment le serveur traite une connexion

1. Quand un client se connecte, le moteur accepte la connexion et appelle `HandleAccept` avec un identifiant de type `Conn`.
2. À l’arrivée des données, `HandleData` reçoit le même `Conn` et une tranche d’octets valide uniquement pendant le rappel. Le gestionnaire d’écho demande au moteur de renvoyer une copie des données sur cette connexion.
3. Une fois l’écriture locale terminée, le moteur appelle `HandleWritten` avec l’identifiant de connexion et le nombre d’octets écrits. Le client peut continuer à envoyer des données sur la même connexion.

La boucle d’événements sert les deux clients sur la même goroutine. Pour que chacun puisse progresser, veillez à ce que chaque [fonction de rappel](handler.go) soit brève et non bloquante.

## Des octets aux messages

Une ligne peut arriver en plusieurs lectures TCP. `HandleData` peut recevoir `"he"`, puis `"llo\n"`. Pour compter les lignes, repérez le saut de ligne (`\n`) envoyé quand vous appuyez sur Entrée.

Ajoutez un *middleware* pour regrouper les octets en lignes complètes avant de les transmettre au gestionnaire. Dans `main.go`, ajoutez `"fmt"` aux imports. Conservez `main` et remplacez uniquement le corps de `serve`.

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

`urex.Apply` place `splitLines` en amont de `ServeMux`. Chaque fois que `LineBoundary` détecte un saut de ligne, le multiplexeur transmet la ligne complète aux gestionnaires dans leur ordre d’enregistrement. Le compteur est incrémenté en premier, puis le gestionnaire d’écho renvoie la ligne, saut de ligne compris.

La deuxième lecture complète `hello` et fournit une ligne vide. Le décodeur garde `"by"` en mémoire jusqu’à ce que la lecture suivante complète `bye`.

| Octets lus en une fois | Lignes transmises au multiplexeur | Total |
|---|---|---|
| `"he"` | Aucune pour l’instant | 0 |
| `"llo\n\nby"` | `"hello\n"` et `"\n"` | 2 |
| `"e\n"` | `"bye\n"` | 3 |

Relancez le serveur avec `go run .` et reconnectez-vous avec `nc 127.0.0.1 9000`. Envoyez `hello`, une ligne vide et `bye`. Après les trois réponses, appuyez sur Ctrl+C dans le terminal du serveur pour voir `lines=3`. [Serveur avec compteur](docs/middleware/README.md#count-and-echo-lines) · [Formats des messages](docs/middleware/README.md#matching-the-wire-format)

## D’une fonction de rappel à un protocole

Maintenant que le décodeur fournit des lignes complètes, le gestionnaire peut traiter chaque ligne comme une requête. Ce *protocole* transforme `hello` en `HELLO`, envoie la réponse et attend la fin de l’écriture locale avant de traiter la ligne suivante.

Dans `main.go`, retirez `"fmt"` si vous l’avez ajouté pour le compteur. Importez `"bytes"` et [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont), puis remplacez à nouveau le corps de `serve`.

```go
upper := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.EffRequestReplyProtocol(conn, bytes.ToUpper)
})
splitLines := urex.MessageBoundaryMiddleware(urex.LineBoundary())
handler := urex.Apply(upper, splitLines)
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", handler)
```

Relancez le serveur avec `go run .` et reconnectez-vous avec `nc 127.0.0.1 9000`. Envoyez `hello` et `bye` sur deux lignes. Le serveur répond `HELLO` et `BYE` et garde la connexion ouverte. Appuyez sur Ctrl+C pour l’arrêter.

La fonction passée à `NewEffHandler` s’exécute une fois par connexion acceptée. Elle renvoie un [`kont.Eff`](https://code.hybscloud.com/kont) qui décrit le protocole de la connexion `conn`.

`EffRequestReplyProtocol` appelle `bytes.ToUpper` une fois par ligne. Pour personnaliser la réponse, passez votre propre fonction de type `func([]byte) []byte`. Renvoyez une réponse non vide pour continuer ou `nil` pour fermer la connexion. [Exemple de dialogue](examples/request-reply/README.md)

Une seule lecture peut livrer les deux lignes à la fois, sous la forme `"hello\nbye\n"`. Pendant que le protocole attend la fin de l’écriture locale de `"HELLO\n"`, `EffHandler` place une copie de la deuxième ligne dans la file d’attente. Dès que `HandleWritten` relance le protocole, la réception suivante peut utiliser cette copie. [Mise en attente des données](effhandler_internal_test.go)

### Essayer le protocole sans socket

Pour la connexion `1`, passez `"hello\n"` comme résultat de la lecture et examinez la réponse prévue. Indiquez ensuite que les six octets ont été écrits, saut de ligne compris.

[`kont.Reify`](https://code.hybscloud.com/kont) transforme le protocole en une expression que vous pouvez exécuter pas à pas. [`kont.StepExpr`](https://code.hybscloud.com/kont) avance jusqu’à la première réception. Le résultat, `recv`, est une *suspension*. Elle conserve l’opération en attente et le code à exécuter lorsque vous fournirez le résultat.

Créez `protocol_test.go` à côté de `main.go`. Déclarez `package main` et importez `"bytes"`, `"fmt"`, [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) et `"code.hybscloud.com/urex"`. Placez le code suivant dans `func Example()`.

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

Dans `echo`, exécutez `go test -run '^Example$' .`. Go compare les deux lignes produites au commentaire `// Output:`. Si elles correspondent, le test affiche `ok`.

Chaque appel à `Resume` fournit un résultat et fait avancer le protocole jusqu’à l’opération suivante. Examinez l’écriture prévue avec `send.Op()`, puis vérifiez le type de l’opération qui suit cette écriture.

| Appel | Étape suivante du protocole | Sortie attendue |
|---|---|---|
| `recv.Resume([]byte("hello\n"))` | Préparer la réponse en majuscules. | `"HELLO\n"` |
| `send.Resume(len(reply))` | Attendre la ligne suivante. | `urex.RecvDataOp` |

Une suspension ne peut reprendre qu’une fois. Dans ce test, chaque appel à `Resume` renvoie une nouvelle suspension. Le test s’arrête après une réponse, donc `next.Discard()` abandonne la réception en attente. [Tests du protocole](protocol_test.go)

### Un seul échange par connexion

Ce protocole renvoie le premier bloc lu et ferme la connexion à la fin de l’écriture. Sans décodeur de lignes, le bloc peut ne contenir qu’une partie d’une ligne.

Dans `main.go`, gardez l’import de [`"code.hybscloud.com/kont"`](https://code.hybscloud.com/kont) et retirez `"bytes"` si vous l’aviez ajouté pour la conversion en majuscules. Remplacez le corps de `serve` par ce code.

```go
echo := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.RecvBind(conn, func(data []byte) kont.Eff[struct{}] {
		return urex.SendThen(conn, data, urex.PerformClose(conn))
	})
})
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

`RecvBind` transmet le premier bloc à la fonction. `SendThen` attend la fin de l’écriture locale avant d’exécuter `PerformClose`.

Relancez le serveur avec `go run .`. Dans le terminal du client, envoyez un octet avec netcat pour OpenBSD.

```sh
printf 'x' | nc 127.0.0.1 9000 | wc -c
```

`printf` envoie `x` sans saut de ligne. Le serveur renvoie cet octet et ferme la connexion, donc `wc -c` affiche `1`. Relancez la commande pour ouvrir une nouvelle connexion. [Renvoyer un bloc puis fermer](examples/effect-protocol/README.md)

Pour voir comment décrire les deux côtés d’un échange, consultez [Client et serveur](examples/client-dual/README.md) et [Sessions locales](examples/session-workflow/README.md).

## Répondre après la fin du flux d’entrée

Le [serveur TCP avec contrôle d’autorisation](examples/guarded-runtime/README.md#follow-one-reply) attend exactement deux octets suivis de la fin de l’entrée (EOF). Le client envoie `07 35` en hexadécimal, ferme la connexion en écriture et continue à lire.

`ByteStream` signale séparément les données et la fin de l’entrée. Une fois la longueur confirmée par l’EOF, le serveur inverse les bits du second octet et répond `07 ca`.

Utilisez maintenant ces deux octets comme clé d’un capteur. Pour la clé `07 35`, la recherche donne une mesure de 42. Le serveur place un octet d’état avant la mesure pour permettre au client de distinguer une valeur nulle d’une clé inconnue.

### Lancer le service de recherche

1. Dans `echo`, créez le répertoire `lookup` et copiez-y les fichiers [`main.go`](examples/guarded-runtime/main.go) et [`reply.go`](examples/guarded-runtime/reply.go) du serveur avec contrôle d’autorisation.
2. Ouvrez `lookup/reply.go` et repérez `prepareReply`. Remplacez toute l’affectation qui commence par `worker :=`, y compris la fonction anonyme jusqu’à la fermeture `})`, par la seule ligne [`worker := sess.ExprRecvBind(lookup)`](https://code.hybscloud.com/sess).
3. Ajoutez ce code à la fin de `lookup/reply.go`. Quand `ok` vaut vrai, la réponse contient un octet d’état égal à zéro suivi de la mesure.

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

Arrêtez le serveur précédent avec Ctrl+C. Dans le terminal du serveur, lancez le service de recherche depuis `echo`. Envoyez la requête dans la minute qui suit le démarrage.

```sh
go run ./lookup -listen 127.0.0.1:9000
```

Dans le terminal du client, envoyez la clé avec `printf`. Les séquences d’échappement octales `\007` et `\065` produisent les octets `07 35` en hexadécimal. L’option `-N` de netcat pour OpenBSD ferme la connexion en écriture à la fin de la saisie et `od` affiche la réponse en hexadécimal. [Manuel de netcat pour OpenBSD](https://man.openbsd.org/nc#N)

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

Dans la réponse `00 2a`, `00` indique que la clé existe et `2a` représente la mesure 42 en hexadécimal.

Le serveur s’arrête après une requête. Pour essayer une autre clé, redémarrez-le et changez la deuxième séquence d’échappement octale (`\065`) dans la commande du client.

| Seconde séquence d’échappement | Clé | Réponse | Signification |
|---|---|---|---|
| `\065` | `07 35` | `00 2a` | La mesure vaut 42 (`2a` en hexadécimal). |
| `\066` | `07 36` | `00 00` | La mesure vaut zéro. |
| `\067` | `07 37` | `01 00` | La clé est absente. |

### Comment la mesure parvient au client

Ces extraits montrent comment le service passe de la clé `07 35` à la réponse `00 2a`. Aucune modification du code n’est nécessaire.

#### Reconnaître une clé complète

`OnData` peut livrer la clé en plusieurs fragments. Même après deux octets, un troisième peut encore arriver. Seul `OnEnd` confirme la longueur définitive.

Dans [`reply.go`](examples/guarded-runtime/reply.go), [`tempo.Both`](https://code.hybscloud.com/tempo) transmet chaque événement à deux observateurs. L’un mémorise la clé et sa longueur, l’autre indique si l’entrée est terminée. Ici, les deux octets arrivent en deux lectures distinctes.

```go
h := tempo.Both(requestPrefix{}, inputEnded(false))
h = observeBytes(h, []byte{0x07})
h = observeBytes(h, []byte{0x35})
h = h.Step(inputEvent{end: true})
```

`Step` renvoie l’état suivant. Dans le résultat de `h.Observe()`, `input.Left` contient la clé et sa longueur, et `input.Right` indique si la fin de l’entrée a été atteinte.

| Événement | Octets de la clé reçus | Entrée terminée | Étape suivante |
|---|---|---|---|
| Première lecture | `07` | Non | Attendre le second octet. |
| Deuxième lecture | `07 35` | Non | Attendre la fin du flux pour confirmer la longueur. |
| Fin du flux d’entrée (EOF) | `07 35` | Oui | Rechercher la mesure. |

Le serveur atteint le même état, qu’il reçoive `07 35` en une ou deux lectures. Il ne conserve que la clé, sa longueur et l’indicateur de fin d’entrée. Le moteur peut donc libérer chaque bloc reçu dès le retour de `OnData`.

#### Préparer la réponse une seule fois

`wireReply.prepareReply` utilise [sess](https://code.hybscloud.com/sess) pour relier deux rôles locaux. `front` envoie la clé à `worker`, qui appelle `lookup` et renvoie le résultat.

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

[`sess.RunExpr`](https://code.hybscloud.com/sess) exécute cet échange local et stocke `00 2a` dans `r.body`. Il reste à envoyer la réponse au client. [`kont.ExprPerform(r)`](https://code.hybscloud.com/kont) décrit l’écriture sur le socket et [`takt.Step`](https://code.hybscloud.com/takt) suspend l’exécution juste avant cette écriture. Le serveur conserve la suspension dans `pending`.

Dans l’exemple de conversion en majuscules, le calcul reprenait à la fin de l’écriture locale avec le nombre d’octets écrits. Ici, la suspension est de type [`*kont.Suspension[*urex.Receipt]`](https://code.hybscloud.com/kont). Le calcul reprend avec un reçu dès que le moteur accepte la réponse. Le reçu permet ensuite de suivre l’écriture.

#### Vérifier l’autorisation à chaque tentative

La réponse est prête, mais l’autorisation du client peut encore changer. Chaque fois que la [boucle d’événements](examples/guarded-runtime/main.go) appelle `replyWriter.offer`, `policy.Local` lit l’autorisation actuelle. [`step.Observe`](https://pkg.go.dev/code.hybscloud.com/cove/step#Observe) l’associe à l’écriture en attente dans une nouvelle vue `view`. Si `view.PendingIf` confirme l’accès, le serveur passe aussitôt `view` à [`takt.AdvanceSuspension`](https://code.hybscloud.com/takt) dans la même goroutine.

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

Le serveur emprunte un tampon avec `ByteStream.Borrow`, y copie la réponse, scelle l’enregistrement avec `Commit` et le soumet à `TrySend`. Dès que le moteur l’accepte, [takt](https://code.hybscloud.com/takt) relance le calcul avec le reçu. À chaque tour de boucle, le serveur appelle `receipt.Observe()` pour suivre le résultat et le nombre d’octets écrits.

Dans l’exemple ci-dessus, le serveur a l’autorisation d’envoyer la réponse et son unique tampon de sortie est libre. Les [tests du serveur](examples/guarded-runtime/reply_test.go) couvrent également le cas où le tampon est occupé. `Borrow` renvoie alors [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) et le serveur conserve `pending`. À la tentative suivante, il crée une nouvelle vue `view` pour vérifier l’autorisation sans répéter la recherche.

Les mesures de cet exemple sont fixes. Avec un capteur en temps réel, la mesure pourrait passer de 42 à 43 pendant l’attente. Si la nouvelle tentative réussit, le serveur envoie toujours `00 2a`, soit la mesure initiale de 42. Si l’autorisation a été retirée entre-temps, le serveur abandonne l’écriture en attente et le client atteint la fin du flux sans recevoir de réponse. [Changements d’autorisation et nouvelles tentatives](examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait)

### Vérifier deux fois la même écriture

Vous pouvez essayer les deux décisions sans lancer le serveur. Créez `lookup/lookup_test.go` à côté de `reply.go`. Déclarez `package main` et importez `"fmt"`, [`"code.hybscloud.com/tempo"`](https://code.hybscloud.com/tempo) et [`"code.hybscloud.com/cove/step"`](https://pkg.go.dev/code.hybscloud.com/cove/step). Placez ce code dans `func Example()`.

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

Depuis `echo`, exécutez `go test -run '^Example$' ./lookup`. Les deux contrôles portent sur la même réponse, `00 2a`. Le premier autorise l’écriture et le second la refuse. L’écriture reste en attente après chaque contrôle. Le test peut donc vérifier deux fois l’autorisation et abandonner l’écriture une seule fois.

Une fois que `TrySend` a réussi, un changement d’autorisation ne peut plus annuler cet envoi. Le serveur continue d’interroger le moteur jusqu’à ce qu’il puisse rendre le reçu, même si le délai d’une minute expire.

## Tampons et reprises d’envoi

Dans le serveur d’écho, le tampon d’entrée n’est valable que pendant l’appel à `HandleData`. `Runtime.Send` copie les octets acceptés. Vous pouvez donc réutiliser le tampon d’envoi dès le retour de l’appel.

`HandleWritten` indique le nombre d’octets écrits localement. Si vous devez savoir quand le destinataire a traité le message, demandez-lui d’envoyer un accusé de réception après le traitement.

`Runtime.Send` et `ByteStream.Borrow` peuvent tous deux renvoyer `ErrWouldBlock` de [iox](https://code.hybscloud.com/iox). Pour savoir qui doit réessayer, vérifiez si le moteur a déjà accepté les octets.

| Appel | Résultat | Suite à donner |
|---|---|---|
| `Runtime.Send` | `nil` | Le moteur a mis l’écriture en file d’attente ou l’a soumise au noyau. `HandleWritten` vous signale sa fin. |
| `Runtime.Send` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | Le moteur a accepté les octets. Tant que la connexion reste ouverte, `Poll` réessaie de soumettre l’écriture. Un nouvel envoi de votre part risque de la dupliquer. |
| `Runtime.Send` | `ErrSendQueueFull` | Le moteur a refusé les données avant de les copier. Si leur taille ne dépasse pas `MaxPendingSendBytes`, réessayez après `HandleWritten` sur cette connexion et vérifiez le résultat. Ne fractionnez les envois plus volumineux que si le protocole le permet. |
| `ByteStream.Borrow` | [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox) | Vous n’avez pas encore obtenu de tampon d’écriture. Gardez les données et redemandez un tampon dès que de la place se libère. |

Si la file d’envoi du serveur d’écho est pleine, le gestionnaire fourni appelle `HandleError` avec `ErrSendQueueFull` avant que `HandleData` ne rende la main. Dans cet exemple, `HandleError` ne fait rien, donc le bloc est abandonné sans avertissement. Pour réessayer dans votre propre gestionnaire, gardez une copie des données dans un tampon de taille limitée avant de rendre la main.

Le service de recherche utilise `ByteStream`. Avec `ByteStream` comme avec `Framed`, `Runtime.Send` renvoie `ErrFramedOnly`. Pour envoyer un enregistrement, appelez `Borrow` pour obtenir un tampon, remplissez-le et appelez `Commit` pour sceller un `Record`. Passez cet enregistrement à `TrySend`. Si l’appel échoue, l’enregistrement reste à votre charge. Vous pouvez réessayer dès que les conditions le permettent ou le rendre avec `Record.Return`.

Quand `TrySend` réussit, le moteur prend en charge l’enregistrement et renvoie un `Receipt`. Appelez `Observe` à chaque tour de boucle. Dès que `Done` vaut vrai, `Err` est définitif. Le nombre d’octets de charge utile écrits (`Written`) peut encore augmenter jusqu’à ce que `Released` indique que le moteur a fini d’utiliser le tampon. Lorsque les deux indicateurs sont vrais, vérifiez le résultat et appelez `Receipt.Return` une seule fois pour libérer la place de l’enregistrement, même si l’écriture a échoué. [Reçus d’envoi](docs/native.md#output) · [Réessayer une écriture](agents/skills/retry-a-write.md)

## Attribuer des places aux joueurs

Même si l’écriture locale réussit, il arrive que le client ne reçoive jamais la réponse. Dans le [service de répartition des joueurs](examples/match/README.md), [`dispatch`](dispatch/example_test.go) associe le code ou le chemin de la requête à une action. [`lobby`](lobby) cherche une place pour le joueur et consigne sa décision, y compris en cas de refus. Si un joueur renvoie sa dernière requête dans la même session encore active et que le serveur autorise cette nouvelle tentative, il reçoit la décision initiale.

Utilisez [`lobby.NewWithPolicy`](lobby/example_test.go) pour privilégier la salle ouverte la moins occupée ou choisir une autre politique d’attribution.

Lorsqu’un joueur rejoint une salle, les autres joueurs peuvent le voir apparaître sans que personne ne se déplace. [`interest`](interest/examples/scene/README.md) calcule ce que voit chaque joueur. [Suivre une requête à travers deux boucles TCP](examples/lobbytcp/README.md) · [Comparer les vues des joueurs](examples/roomview/README.md)

### Une règle d’invitation

Le premier joueur peut entrer librement. Tant qu’au moins une place est occupée dans l’ensemble des salles, les nouveaux arrivants doivent avoir une invitation. Dans [`ExampleRequireEffects`](lobby/example_test.go), seul le joueur 9 en a une.

| Joueur | Places occupées avant la demande | Vérification de l’invitation | Sortie de l’exemple |
|---|---|---|---|
| 7 | 0 | Inutile | `7 true` |
| 8 | 1 | Aucune invitation | `8 false` |
| 9 | 1 | Invitation reçue | `9 true` |

Le joueur 8 n’a pas obtenu de place. Une seule place est donc occupée quand le joueur 9 demande à entrer.

Avec [tempo](https://code.hybscloud.com/tempo), `lobby.History` met à jour le nombre de places occupées à chaque changement d’affectation confirmé. Une expression [kont](https://code.hybscloud.com/kont) lit ce nombre et demande si le joueur a une invitation uniquement quand une place est occupée. Le gestionnaire reçoit une vue [`cove.View`](https://code.hybscloud.com/cove) qui associe la question à la candidature en cours et lui permet de vérifier l’identifiant du joueur.

### Réessayer après la perte d’une réponse

Supposons qu’un joueur demande une place avec le numéro de séquence 1 et le code `0x2101`. Le serveur renvoie `PoolFull`, mais la réponse se perd. Une place se libère ensuite. Le client renvoie sa dernière requête dans la même session, toujours active, en utilisant le chemin équivalent `/match/fill`. Si le joueur est toujours autorisé, le serveur renvoie la décision initiale `PoolFull`. Une nouvelle requête portant le numéro de séquence 2 peut obtenir la place. [Identité d’une requête](examples/match/README.md#retry-under-another-name)

<a name="design-principles"></a>

## Choisir une API d’E/S

Le serveur d’écho confie la boucle de `Runtime` à `ListenAndServe`. Le service de recherche appelle directement `Poll`. Tous deux suivent le [modèle Proactor](https://www.dre.vanderbilt.edu/~schmidt/PDF/Proactor.pdf). Vous soumettez une opération et traitez son résultat plus tard, à réception de la *notification de fin d’opération*.

| API | Utilisation |
|---|---|
| [`Runtime`](agents/surfaces/runtime.md) | Traitez les connexions, les paquets et les événements d’horloge dans des fonctions de rappel. Le moteur gère les sockets qu’il accepte. |
| [`Backend`](agents/surfaces/backend.md) | Soumettez des opérations individuelles, comme la lecture d’un fichier, et associez chaque résultat à sa requête grâce à un jeton. |
| [`LoopBackend`](agents/surfaces/loop-backend.md) | Laissez une boucle [`takt.Loop`](https://code.hybscloud.com/takt) reprendre un calcul suspendu dès que son opération d’E/S se termine. [Exemple d’exécution](examples/runner/README.md) |
| [`StreamBackend`](agents/surfaces/stream.md) | Abonnez-vous une fois pour recevoir une suite d’événements, comme les connexions successives sur un socket en écoute. |

### Piloter votre propre boucle

Pour configurer vous-même la boucle, créez le moteur avec `NewRuntime`, ouvrez un point d’écoute avec `Listen` et appelez `Run`. Pour un client TCP, lancez la connexion avec `Connect` et envoyez la première requête depuis `HandleConnect`. Avec l’API par défaut des gestionnaires TCP, vous pouvez utiliser `RegisterTimer` pour déclencher `HandleTicked` périodiquement, par exemple pour afficher le nombre de requêtes.

Si votre application possède déjà une boucle d’événements, appelez `Start` une fois, puis `Poll` à chaque tour. En l’absence d’activité, `Poll` renvoie [`iox.ErrWouldBlock`](https://code.hybscloud.com/iox). Profitez-en pour effectuer une autre tâche ou patientez avant le prochain appel. Pour terminer, appelez `Shutdown` dans la même goroutine. Si cet appel renvoie `ErrDrainTimeout`, rappelez `Shutdown` plus tard dans cette goroutine. [Pilotage manuel](examples/discard/README.md) · [Politiques de connexion](docs/policy.md)

### Messages TCP et paquets UDP

Le service de recherche utilise `ByteStream` parce que son protocole définit le format des données. Pour des messages précédés de leur longueur, utilisez `Framed`. Il inscrit la longueur de chaque charge utile en tête du message au format `framer.BinaryStream` pour que le destinataire puisse délimiter les messages. Les deux API permettent au serveur de répondre après que le client a fini d’écrire. [Échange de trames](examples/native-framed/README.md) · [Flux d’octets](docs/transports.md#raw-streams)

UDP préserve les limites des datagrammes. Un capteur peut donc envoyer une mesure par datagramme. Dans `DatagramOptions.OnPacket`, le paramètre `view` est un `PacketView` emprunté le temps du rappel. Vérifiez `view.Info().Truncated` avant d’interpréter `view.Bytes()` comme une mesure complète. `view.Info().Peer` indique l’adresse de l’expéditeur. Pour conserver le paquet, appelez `Retain` pendant le rappel, puis rendez le tampon emprunté avec `Return` quand vous avez terminé.

Créez le gestionnaire de paquets avec `NewDatagrams` et installez son `Middleware()` avant de créer le moteur. Passez ensuite à `BindFD` le descripteur de fichier d’un socket UDP déjà lié à une adresse. Si l’appel réussit, le moteur prend en charge le socket. En cas d’échec, le descripteur reste à votre charge. [Configuration UDP](docs/transports.md#addressed-datagrams) · [Échange de paquets](examples/README.md#observe-packet-boundaries)

### Lire un fichier

Pour lire un fichier, vous pouvez soumettre l’opération directement à `Backend`. Supposons que vous parcouriez un fichier et que vous ayez parfois besoin de consulter des données situées plus loin. Une lecture à un décalage explicite laisse la position courante inchangée.

Partez du début d’un fichier contenant `abcdefghijklmnop`. Soumettez une opération `ReadOp` à la fois avec un tampon de quatre octets. Avec un `Offset` de `-1`, la lecture commence à la position courante et la fait avancer. Les autres valeurs valides désignent une position en octets à partir de zéro au début du fichier. À la troisième lecture, allez directement au `m` à la position `12`. La prochaine lecture séquentielle commencera toujours au `i`.

| `Offset` | Octets lus | Prochaine position de lecture séquentielle |
|---|---|---|
| `-1` | `abcd` | 4 |
| `-1` | `efgh` | 8 |
| `12` | `mnop` | 8 |
| `-1` | `ijkl` | 12 |

Conservez le jeton renvoyé par `Backend.Submit` en cas de succès. Passez une tranche non vide à `Backend.Poll(completions)`. En l’absence d’activité, l’appel renvoie `(0, nil)`. S’il renvoie `(n, nil)`, associez chaque `Completion.Token` de `completions[:n]` à sa requête avant de soumettre d’autres opérations. Une nouvelle opération peut réutiliser n’importe quel jeton de ce lot.

Gardez le fichier ouvert et laissez le tampon intact jusqu’à la fin de la lecture. Vérifiez le champ `Err` du résultat avant d’utiliser `Value.Res` comme nombre d’octets lus. [Exemples de lecture et d’écriture](operation_test.go) · [Durée de vie des ressources](agents/INDEX.md)

## Plateformes prises en charge

Les architectures prises en charge sont amd64, arm64, riscv64 et loong64. Sur arm64, la compilation par défaut exige FEAT_LSE2. Pour la production et les mesures de performance, utilisez le compilateur Go doté des intrinsèques `atomix`, qui insère les opérations atomiques au point d’appel. [Versions du compilateur](https://github.com/hayabusa-cloud/go/releases)

Par défaut, chaque anneau enregistre 64 Mio de tampons. Fixez la limite de mémoire verrouillable (`RLIMIT_MEMLOCK`) de façon à couvrir les tampons et les files d’attente du noyau pour tous les anneaux actifs sous le même compte. [Exemples de dimensionnement et mesures de performance](docs/performance.md#locked-memory)

Le projet s’inspire de [sox](https://code.hybscloud.com/sox).

## Licence

[Licence MIT](LICENSE).

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
