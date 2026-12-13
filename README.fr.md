# urex

[![Go Reference](https://pkg.go.dev/badge/code.hybscloud.com/urex.svg)](https://pkg.go.dev/code.hybscloud.com/urex)
[![Benchmarks](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml/badge.svg?branch=main)](https://github.com/hayabusa-cloud/urex/actions/workflows/benchmarks.yml)
[![Coverage](https://codecov.io/gh/hayabusa-cloud/urex/branch/main/graph/badge.svg)](https://codecov.io/gh/hayabusa-cloud/urex)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md) | [日本語](README.ja.md) | **Français**

`urex` est un moteur d’E/S réseau asynchrones pour Go sous Linux. Une seule goroutine pilote la boucle `io_uring` et appelle vos gestionnaires à mesure que les opérations se terminent. Pendant qu’une écriture est en cours sur une connexion, la boucle peut traiter les lectures sur une autre.

## Un serveur d’écho TCP

Le gestionnaire d’écho renvoie chaque bloc d’octets sur la connexion où il l’a reçu. Dans `func serve(ctx context.Context) error`, utilisez `NewEchoHandler(nil)` pour que `ListenAndServe` associe le gestionnaire au moteur qu’il crée.

```go
echo := urex.NewEchoHandler(nil)
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

Lancez le programme complet et connectez-vous depuis un second terminal avec `nc 127.0.0.1 9000`. Tapez `hello` puis appuyez sur Entrée pour en recevoir l’écho. Ctrl+C dans le terminal du serveur l’arrête. [Installation](#installation) · [Programme complet](examples/echo/README.md#run-the-server)

## Des octets aux messages

Avec TCP, une ligne peut arriver en plusieurs lectures et une seule lecture peut contenir plusieurs lignes. Pour compter les lignes et les renvoyer entières, ajoutez `fmt` aux imports du programme et remplacez l’instruction `return` ci-dessus par ce code.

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

`ServeMux` implémente `Handler`. Avec `Apply`, vous pouvez donc l’envelopper dans un `Middleware` qui découpe les données en lignes. Même si `he` et `llo\n` arrivent en deux lectures, `ServeMux` reçoit `hello\n` en un seul appel. Il appelle ensuite les fonctions de traitement dans leur ordre d’inscription. Le compteur augmente en premier, puis le gestionnaire d’écho reçoit la même ligne, saut de ligne compris.

Envoyez `hello`, une ligne vide puis `bye`, en appuyant sur Entrée après chaque ligne. Une fois les trois échos reçus, arrêtez le serveur. Il affiche `lines=3`. [Serveur avec compteur](docs/middleware/README.md#count-and-echo-lines) · [Répondre en majuscules](examples/request-reply/README.md) · [Formats de trame](docs/middleware/README.md#matching-the-wire-format)

`Framed` envoie et reçoit des messages au format `framer.BinaryStream`. Le préfixe indique la longueur de la charge utile, si bien qu’un message vide occupe un octet (`0x00`). Utilisez `ByteStream` si votre protocole définit son propre encodage. Avec les deux transports, le serveur peut encore répondre après une fin normale du flux d’entrée (EOF). [Échanger des trames](examples/native-framed/README.md) · [Répondre après EOF](examples/guarded-runtime/README.md) · [Flux d’octets et datagrammes](docs/transports.md)

UDP préserve les limites et l’adresse source de chaque datagramme, même lorsque sa charge utile est vide. [Exemples de datagrammes](examples/README.md#observe-packet-boundaries)

## Tampons et reprises d’envoi

`HandleData` vous prête le tampon d’entrée le temps du rappel. Pour une écriture TCP non vide, `Runtime.Send` copie les octets qu’il accepte. Vous pouvez réutiliser votre propre tampon d’envoi dès le retour de l’appel.

| Appel | Résultat | Suite à donner |
|---|---|---|
| `Runtime.Send` | `nil` | Le moteur a mis l’écriture en file d’attente ou l’a soumise au noyau. `HandleWritten` vous signale sa fin. |
| `Runtime.Send` | `iox.ErrWouldBlock` | Le moteur a accepté les octets. Tant que la connexion reste ouverte, `Poll` réessaie de soumettre l’écriture. Un nouvel envoi de votre part risque de la dupliquer. |
| `Runtime.Send` | `ErrSendQueueFull` | Le moteur a refusé les données avant de les copier. Si leur taille ne dépasse pas `MaxPendingSendBytes`, réessayez après `HandleWritten` sur cette connexion et vérifiez le résultat. Fractionnez les envois plus volumineux. |
| `ByteStream.Borrow` | `iox.ErrWouldBlock` | Vous n’avez pas encore obtenu de tampon d’écriture. Gardez les données et redemandez un tampon dès que de la place se libère. |

Le gestionnaire d’écho signale `ErrSendQueueFull` à `HandleError` et abandonne le bloc. Pour retenter l’envoi dans votre propre gestionnaire, gardez une copie dans un tampon de capacité bornée avant de quitter `HandleData`. `HandleWritten` signale la fin d’une écriture locale. Si vous devez savoir que le destinataire a traité le message, prévoyez un accusé de réception.

Le `Record` scellé reste à votre charge jusqu’au succès de `Framed.TrySend`. Appelez alors `Observe` sur le `Receipt` renvoyé. `Done` indique que le résultat local (`Err`) est définitif. Le nombre d’octets de charge utile (`Written`) peut encore augmenter jusqu’à la libération des blocs (`Released`). Appelez `Receipt.Return` une fois les deux indicateurs actifs.

Une trame vide contient un en-tête et aucun octet de charge utile. Même si l’envoi échoue avec `Written == 0`, le destinataire peut avoir reçu le message vide en entier. [Suivi d’un envoi](docs/native.md#output) · [Ce que le destinataire peut recevoir](examples/native-framed/README.md#what-the-receiver-can-see-after-a-failed-send)

<a name="design-principles"></a>

## Choisir une API d’E/S

Dans le modèle Proactor, vous soumettez une opération, puis traitez sa notification d’achèvement. Le choix de l’interface dépend du code qui pilote la boucle et de la manière dont vous souhaitez recevoir le résultat. [Le modèle Proactor](https://www.dre.vanderbilt.edu/~schmidt/PDF/Proactor.pdf)

| API | Rôle |
|---|---|
| [`Runtime`](agents/surfaces/runtime.md) | Gère les connexions TCP, les datagrammes UDP et les temporisateurs. Utilisez `Run` ou pilotez la boucle avec `Start` et `Poll`. Le moteur reste propriétaire des sockets acceptés. Gardez les callbacks courts. |
| [`Backend`](agents/surfaces/backend.md) | Soumettez des opérations à résultat unique et associez chaque résultat à son jeton. Gardez les tampons d’E/S ordinaires valides jusqu’à réception du résultat de l’opération. En cas de succès, `AcceptOp` et `OpenAtOp` vous confient un descripteur de fichier à transférer ou à fermer. |
| [`LoopBackend`](agents/surfaces/loop-backend.md) | Laissez une boucle `takt.Loop` reprendre un calcul suspendu à la fin d’une opération à résultat unique. Pour appeler `Loop.Drain` avant la fin des opérations, enregistrez les jetons natifs renvoyés par `LoopBackend.Submit` et conservez chaque tampon jusqu’à réception du résultat correspondant. |
| [`StreamBackend`](agents/surfaces/stream.md) | Un seul abonnement fournit plusieurs connexions acceptées ou résultats de lecture. Vérifiez `HasValue` même pour le dernier événement (`More == false`). Si `Value.HasBuffer` est vrai, la réception indique le groupe et l’identifiant du tampon, même en cas d’erreur. Transférez ou fermez chaque socket accepté. |

Consultez l’[index par tâche](agents/INDEX.md) pour savoir quelles ressources votre code doit gérer et quand il peut les libérer. [Politiques de connexion](docs/policy.md) · [Exemples par tâche](examples/README.md)

## Du callback au protocole

Pour renvoyer un seul bloc puis fermer la connexion, importez `code.hybscloud.com/kont` et remplacez le corps de `serve` dans le serveur d’écho TCP initial.

```go
echo := urex.NewEffHandler(nil, func(conn urex.Conn, _ *urex.Runtime) kont.Eff[struct{}] {
	return urex.RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
		return urex.SendThen(conn, data, urex.PerformClose(conn))
	})
})
return urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:9000", echo)
```

`NewEffHandler` lance un `kont.Eff` pour chaque connexion acceptée. `RecvBind` fournit le premier bloc. Avec `SendThen`, la fermeture demandée par `PerformClose` a lieu une fois l’écriture locale terminée. [Renvoyer un bloc puis fermer](examples/effect-protocol/README.md)

Supposons maintenant qu’un client envoie une clé de deux octets par TCP pour consulter la mesure d’un capteur, puis ferme la connexion en écriture. Un troisième octet invaliderait la requête. Le serveur attend donc la fin du flux d’entrée (EOF) pour consulter la mesure en mémoire. Avec `ByteStream`, il peut encore répondre. S’il doit attendre qu’un tampon se libère, il conserve le résultat et vérifie à nouveau l’autorisation d’envoi à la tentative suivante.

| Ce que vous voulez faire | Comment procéder |
|---|---|
| Reconnaître une clé complète · [`tempo`](https://code.hybscloud.com/tempo) | Associez avec `tempo.Both` l’état de la clé et celui de la fin de flux. Dans `OnData`, utilisez `Step` pour garder jusqu’à deux octets et signaler tout excédent. Dans `OnEnd`, enregistrez la fin de flux pour `urex.Input`. Lisez les deux états avec `Observe`. |
| Décrire la recherche et sa réponse · [`sess`](https://code.hybscloud.com/sess) | Associez le `sess.ExprSendThen` du gestionnaire de requêtes au `sess.ExprRecvBind` du rôle chargé de la recherche. Pour la réponse, ce rôle envoie et le gestionnaire reçoit. `sess.RunExpr` renvoie un résultat par rôle local. Transmettez celui du gestionnaire au code qui écrit sur le socket. |
| Attendre qu’une place se libère pour l’envoi · [`kont`](https://code.hybscloud.com/kont) | Décrivez l’écriture de la valeur obtenue avec `kont.ExprPerform` et récupérez la suspension avec `takt.Step`. Si `ByteStream.Borrow` renvoie `iox.ErrWouldBlock`, conservez la suspension. À la prochaine tentative, vous pourrez envoyer la même valeur sans refaire la recherche. |
| Faire respecter le droit d’envoyer · [`cove`](https://code.hybscloud.com/cove) | Avant chaque tentative, relisez l’autorisation de la connexion avec `Policy.Local` et vérifiez l’écriture en attente avec `cove.CheckSuspensionExpr`. Si la connexion n’est plus active ou si l’autorisation a été révoquée, abandonnez la suspension. |

Dans la goroutine qui pilote `Runtime.Poll`, passez le répartiteur et la suspension vérifiée à `takt.AdvanceSuspension`. Une fois l’enregistrement accepté par `ByteStream.TrySend`, gardez le reçu même si l’autorisation change. Rendez-le avec `Receipt.Return` lorsque `Done` et `Released` sont tous deux vrais.

### Lancer le service de recherche

Créez un répertoire `lookup` dans le module de votre application et copiez-y les fichiers `main.go` et `reply.go` de l’exemple TCP avec contrôle d’autorisation. Dans `reply.go`, ajoutez cette table et cette fonction au niveau du paquet. Dans `prepareReply`, remplacez la définition de `worker` par `worker := sess.ExprRecvBind(lookup)`. [Code du serveur](examples/guarded-runtime/main.go) · [Code du protocole](examples/guarded-runtime/reply.go)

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

Dans `lookup`, lancez le serveur avec `go run . -listen 127.0.0.1:9000`. Dans un second terminal, utilisez la version OpenBSD de netcat pour envoyer la clé et fermer la connexion en écriture côté client. [Manuel de netcat pour OpenBSD](https://man.openbsd.org/nc#N)

```sh
printf '\007\065' | nc -N 127.0.0.1 9000 | od -An -tx1
```

La commande envoie la clé `07 35` et affiche `00 2a`. L’octet d’état `00` indique que la clé existe, et `2a` est la mesure, soit 42 en décimal. Relancez le serveur pour chaque requête. Remplacez la seconde séquence d’échappement octale par `\066` pour essayer la clé `07 36` (mesure égale à zéro, `00 00`) ou par `\067` pour essayer `07 37` (clé inconnue, `01 00`).

Si la clé a une longueur incorrecte ou si l’autorisation d’envoi est révoquée avant une nouvelle tentative, le client atteint la fin du flux sans recevoir de réponse. [Nouvelle tentative et révocation](examples/guarded-runtime/README.md#what-happens-when-the-write-has-to-wait) · [Exécuter un calcul avec takt](examples/runner/README.md)

## Réessayer après la perte d’une réponse

Même si le serveur a fini d’écrire la réponse, le client peut ne jamais la recevoir. Dans le [protocole des salles](examples/match/README.md), un joueur demande une place dans le groupe 0. Le [lobby](lobby) renvoie `PoolFull`. La réponse se perd, puis une place se libère.

Le joueur utilise le code `0x2101` pour la première demande, puis le chemin `/match/fill` pour la relancer. Avec [dispatch](dispatch/example_test.go), vous pouvez associer les deux noms à la même action ou en choisir un seul.

Le serveur vérifie de nouveau l’autorisation. Si le joueur est toujours autorisé et répète sa demande dans la même session avec le numéro de séquence 1, il reçoit la décision initiale, `PoolFull`. Une nouvelle demande portant le numéro 2 permet au joueur d’obtenir la place. Dans l’[exemple de visibilité](examples/testdata/roomview/README.md), deux joueurs immobiles peuvent se voir dès qu’ils se retrouvent dans la même salle.

Avec [lobby.NewWithPolicy](lobby/example_test.go), vous pouvez privilégier la salle ouverte la moins occupée ou exiger une invitation tant qu’un joueur occupe une place.

## Installation

```sh
go get code.hybscloud.com/urex
```

Utilisez Go 1.27 ou ultérieur et Linux 6.18 ou ultérieur avec `io_uring` activé. Les architectures prises en charge sont amd64, arm64, riscv64 et loong64. Sur arm64, la compilation par défaut exige FEAT_LSE2. Pour la production et les mesures de performance, utilisez le compilateur Go doté des intrinsèques `atomix`, qui insère les opérations atomiques au point d’appel. [Versions du compilateur](https://github.com/hayabusa-cloud/go/releases)

Prévoyez 64 Mio de mémoire verrouillable par anneau dans la configuration par défaut, soit 128 Mio pour exécuter les deux pairs de l’exemple à trames sous le même compte. [Configuration et mesures de performance](docs/performance.md)

Le projet s’inspire de [sox](https://code.hybscloud.com/sox).

## Licence

[Licence MIT](LICENSE).

©2026 [Hayabusa Cloud Co., Ltd.](https://code.hybscloud.com)
