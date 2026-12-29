package join

import (
	"context"
	"crypto/hmac"
	"errors"
)

// Join is the device's side. Make makes its keys, once it is sure whom it joins,
// and gives who it is, for administrators to sign.
func Join(ctx context.Context, box Mailbox, p Place, w Words, make func(context.Context, Invitation) (*Newcomer, error)) (*Invitation, error) {
	sid := newSession()
	e := newExchange(w.password(), p.channel(w[0]), sid, nil)
	if err := send(ctx, box, Hello, hello{Session: sid, Share: e.own}); err != nil {
		return nil, err
	}
	var reply welcome
	if err := receive(ctx, box, Welcome, &reply); err != nil {
		return nil, err
	}
	key, err := e.key(reply.Share, true)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	if !hmac.Equal(reply.Tag, tag(key, sid, reply.Share)) {
		return nil, ErrWords
	}
	var invitation Invitation
	if err := open(key, sid, fromAdmin, reply.Sealed, &invitation); err != nil {
		return nil, err
	}
	if err := invitation.check(p); err != nil {
		return nil, err
	}
	newcomer, err := make(ctx, invitation)
	if err != nil {
		return nil, err
	}
	if newcomer == nil {
		return nil, errors.New("the device made no keys")
	}
	last := answer{Tag: tag(key, sid, e.own)}
	if last.Sealed, err = seal(key, sid, fromDevice, newcomer); err != nil {
		return nil, err
	}
	return &invitation, send(ctx, box, Answer, last)
}
