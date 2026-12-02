package nla

import (
	"encoding/asn1"
	"errors"
	"fmt"
)

const (
	spnegoReject     = 2
	spnegoRequestMIC = 3
)

var (
	oidSPNEGO = asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 2}
	oidNTLM   = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 311, 2, 2, 10}
)

type mechanismReply struct {
	state int
	token []byte
	mic   []byte
}

func derValue(class, tag int, content []byte) ([]byte, error) {
	return asn1.Marshal(asn1.RawValue{Class: class, Tag: tag, IsCompound: true, Bytes: content})
}

func offerMechanism(token []byte) (wire, list []byte, err error) {
	list, err = asn1.Marshal([]asn1.ObjectIdentifier{oidNTLM})
	if err != nil {
		return nil, nil, err
	}
	oid, err := asn1.Marshal(oidSPNEGO)
	if err != nil {
		return nil, nil, err
	}
	type initialToken struct {
		MechanismList asn1.RawValue
		Token         []byte `asn1:"explicit,tag:2"`
	}
	initial, err := asn1.Marshal(initialToken{
		MechanismList: asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: list},
		Token:         token,
	})
	if err != nil {
		return nil, nil, err
	}
	wrapped, err := derValue(asn1.ClassContextSpecific, 0, initial)
	if err != nil {
		return nil, nil, err
	}
	wire, err = derValue(asn1.ClassApplication, 0, append(oid, wrapped...))
	return wire, list, err
}

func mechanismResponse(token, mic []byte) ([]byte, error) {
	encoded, err := asn1.Marshal(struct {
		Token []byte `asn1:"explicit,tag:2"`
		MIC   []byte `asn1:"explicit,optional,tag:3"`
	}{token, mic})
	if err != nil {
		return nil, err
	}
	return derValue(asn1.ClassContextSpecific, 1, encoded)
}

// Accept both a NegotiationToken CHOICE and a bare NegTokenResp SEQUENCE.
func parseMechanismReply(data []byte) (mechanismReply, error) {
	reply := mechanismReply{state: -1}
	var seq asn1.RawValue
	if err := unmarshalExact(data, &seq); err != nil {
		return reply, err
	}
	if seq.Class == asn1.ClassContextSpecific && seq.Tag == 1 && seq.IsCompound {
		if err := unmarshalExact(seq.Bytes, &seq); err != nil {
			return reply, err
		}
	}
	if seq.Class != asn1.ClassUniversal || seq.Tag != asn1.TagSequence || !seq.IsCompound {
		return reply, errors.New("invalid SPNEGO response envelope")
	}
	last := -1
	for fields := seq.Bytes; len(fields) != 0; {
		var field asn1.RawValue
		rest, err := asn1.Unmarshal(fields, &field)
		if err != nil {
			return reply, err
		}
		if field.Class != asn1.ClassContextSpecific || !field.IsCompound || field.Tag <= last || field.Tag > 3 {
			return reply, errors.New("invalid SPNEGO response field")
		}
		last = field.Tag
		fields = rest
		switch field.Tag {
		case 0:
			var state asn1.Enumerated
			if err := unmarshalExact(field.Bytes, &state); err != nil {
				return reply, err
			}
			if state < 0 || state > spnegoRequestMIC {
				return reply, fmt.Errorf("unknown SPNEGO negotiation state %d", state)
			}
			reply.state = int(state)
		case 1:
			var mech asn1.ObjectIdentifier
			if err := unmarshalExact(field.Bytes, &mech); err != nil {
				return reply, err
			}
			if !mech.Equal(oidNTLM) {
				return reply, fmt.Errorf("unsupported SPNEGO mechanism %s", mech)
			}
		case 2:
			if err := unmarshalExact(field.Bytes, &reply.token); err != nil {
				return reply, err
			}
		case 3:
			if err := unmarshalExact(field.Bytes, &reply.mic); err != nil {
				return reply, err
			}
		}
	}
	return reply, nil
}
