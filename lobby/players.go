// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobby

// Each live claim is a node in a digital search tree. Return the link to
// this player or the empty link where it belongs. Each edge fixes one more
// low bit. After 64 edges the only possible resident is the player itself.
func (l *Lobby) playerLink(p Player) *uint32 {
	link := &l.players
	for digits := p; *link != 0; digits >>= 1 {
		c := &l.claims[*link-1]
		if c.player == p {
			break
		}
		link = &c.children[digits&1]
	}
	return link
}

// Continue the search to any descendant leaf. It shares the prefix of the
// retiring player and can take its position without moving session state.
func (l *Lobby) removePlayer(c *claim) {
	hole := l.playerLink(c.player)
	link, leaf := hole, c
	for leaf.children != [2]uint32{} {
		link = &leaf.children[0]
		if *link == 0 {
			link = &leaf.children[1]
		}
		leaf = &l.claims[*link-1]
	}
	id := *link
	*link = 0 // Detach first, even when link belongs to c.
	if leaf != c {
		leaf.children = c.children
		*hole = id
	}
}
