package management

import (
	"context"
	"errors"
	"testing"
)

func TestUninstallRemovesIngressSite(t *testing.T) {
	f := newFixture(t)
	result, err := f.manager.Uninstall(context.Background(), "sample-app", UninstallRequest{
		ConfirmID: "sample-app",
		Directory: f.project,
		Target:    currentServiceTarget("SuperWisdom.SampleApp"),
	}, "admin", "192.0.2.50")
	if err != nil {
		t.Fatalf("Uninstall() error = %v", err)
	}
	if result.State != OperationCompleted {
		t.Fatalf("state = %q", result.State)
	}
	if step := findStepResult(result.Steps, StepIngress); step.Status != StepSucceeded {
		t.Fatalf("ingress step = %#v", step)
	}
	removed := f.ingress.removedServices()
	if len(removed) != 1 || removed[0] != "sample-app" {
		t.Fatalf("removed ingress sites = %#v", removed)
	}
}

func TestUninstallIngressFailureIsRetryable(t *testing.T) {
	f := newFixture(t)
	f.ingress.setFailure(errors.New("nginx -t failed"))
	request := UninstallRequest{
		ConfirmID: "sample-app",
		Directory: f.project,
		Target:    currentServiceTarget("SuperWisdom.SampleApp"),
	}
	_, err := f.manager.Uninstall(context.Background(), "sample-app", request, "admin", "192.0.2.50")
	if err == nil {
		t.Fatal("Uninstall() error = nil")
	}
	operation := operationError(t, err)
	if operation.Code != "ingress_remove_failed" {
		t.Fatalf("code = %q", operation.Code)
	}
	if operation.Operation == nil || operation.Operation.State != OperationPartial {
		t.Fatalf("operation = %#v", operation.Operation)
	}
	if step := findStep(operation.Operation, StepIngress); step.Status != StepFailed {
		t.Fatalf("ingress step = %#v", step)
	}

	f.ingress.setFailure(nil)
	result, err := f.manager.Uninstall(context.Background(), "sample-app", request, "admin", "192.0.2.50")
	if err != nil {
		t.Fatalf("retry Uninstall() error = %v", err)
	}
	if result.State != OperationCompleted {
		t.Fatalf("retry state = %q", result.State)
	}
	if step := findStepResult(result.Steps, StepIngress); step.Status != StepSucceeded {
		t.Fatalf("retry ingress step = %#v", step)
	}
}

func TestUninstallLegacyRecordWithoutIngressStepResumes(t *testing.T) {
	f := newFixture(t)
	request := UninstallRequest{
		ConfirmID: "sample-app",
		Directory: f.project,
		Target:    currentServiceTarget("SuperWisdom.SampleApp"),
	}
	f.ingress.setFailure(errors.New("nginx -t failed"))
	if _, err := f.manager.Uninstall(context.Background(), "sample-app", request, "admin", "192.0.2.50"); err == nil {
		t.Fatal("Uninstall() error = nil")
	}

	record, err := f.manager.loadOperation("sample-app")
	if err != nil {
		t.Fatalf("loadOperation() error = %v", err)
	}
	steps := record.Steps[:0]
	for _, step := range record.Steps {
		if step.Name != StepIngress {
			steps = append(steps, step)
		}
	}
	record.Steps = steps
	if err := f.manager.saveOperation(record); err != nil {
		t.Fatalf("saveOperation() error = %v", err)
	}

	f.ingress.setFailure(nil)
	result, err := f.manager.Uninstall(context.Background(), "sample-app", request, "admin", "192.0.2.50")
	if err != nil {
		t.Fatalf("retry Uninstall() error = %v", err)
	}
	if result.State != OperationCompleted {
		t.Fatalf("retry state = %q", result.State)
	}
	if step := findStepResult(result.Steps, StepIngress); step.Status != StepSucceeded {
		t.Fatalf("ingress step = %#v", step)
	}
}

func findStepResult(steps []StepResult, name string) StepResult {
	for _, step := range steps {
		if step.Name == name {
			return step
		}
	}
	return StepResult{Name: name}
}
