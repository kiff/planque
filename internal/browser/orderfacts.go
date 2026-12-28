package browser

// OrderFactsContract is the worker contract that says which of a control's
// marks is a fact and which a word (Control.OrderWords). planque asks about a
// press that may place an order only on such a worker (MayOrder); on an older
// one it refuses it, by a word or a total alone too (MayPay).
const OrderFactsContract = 15
