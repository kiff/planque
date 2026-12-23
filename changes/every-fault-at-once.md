- A request to connect an app is refused once, with everything that's wrong with it: what planque sees by itself, what the
  app's own API description says, and whether a payment says its currency. `error` says them all, and `also` lists the
  others with their codes. Before, each check stopped at the first fault, and a request was refused once for each.
- A call written as a form takes no argument name with a bracket that the app's description doesn't list: it would set a
  field inside another argument.
