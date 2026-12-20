.PHONY: setup dev build binary install lint test clean generate
ifeq ($(TARGET),telltaled)
build:
	@task recorder
else
build:
	@task build
endif
setup dev binary install lint test clean generate:
	@task $@
