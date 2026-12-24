package main

// ledger is the bills of a provider in the order they were made.
type ledger struct {
	list []*bill
	byID map[string]*bill
}

func (l *ledger) add(b bill) *bill {
	if l.byID == nil {
		l.byID = map[string]*bill{}
	}
	l.list = append(l.list, &b)
	l.byID[b.ID] = &b
	return &b
}

func (l *ledger) ofOrder(order string) *bill {
	for _, b := range l.list {
		if b.Order == order {
			return b
		}
	}
	return nil
}

func (l *ledger) copies() []bill {
	all := make([]bill, 0, len(l.list))
	for _, b := range l.list {
		all = append(all, *b)
	}
	return all
}
