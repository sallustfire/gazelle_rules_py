from api import foo

WHICH = foo if isinstance(foo, str) else foo.WHO
