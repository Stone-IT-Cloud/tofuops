package fakes

import (
	"context"
	"fmt"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

// FakeDynamo is an in-memory DynamoAPI. A missing table answers ErrNotFound and
// a second CreateTable answers ErrAlreadyExists.
type FakeDynamo struct {
	Recorder
	ErrorInjector
	// Account and Region name the account and region the fake ARNs use.
	Account string
	Region  string
	tables  map[string]*fakeTable
}

// fakeTable is the stored state of the lock table.
type fakeTable struct {
	table awsapi.Table
	pitr  bool
}

// SeedTable stores a table description without recording a call.
func (f *FakeDynamo) SeedTable(table awsapi.Table) {
	f.ensure()
	f.tables[table.Name] = &fakeTable{table: table, pitr: table.PITREnabled}
}

// PITREnabled reports whether EnablePITR reached the table.
func (f *FakeDynamo) PITREnabled(tableName string) bool {
	stored, ok := f.tables[tableName]
	return ok && stored.pitr
}

// DescribeTable returns the table description.
func (f *FakeDynamo) DescribeTable(ctx context.Context, tableName string) (awsapi.Table, error) {
	f.Record("DescribeTable", tableName)
	if err := f.injected("DescribeTable"); err != nil {
		return awsapi.Table{}, err
	}
	stored, err := f.table(tableName)
	if err != nil {
		return awsapi.Table{}, err
	}
	return stored.table, nil
}

// DescribePITR reports whether point-in-time recovery is enabled on a table.
func (f *FakeDynamo) DescribePITR(ctx context.Context, tableName string) (bool, error) {
	f.Record("DescribePITR", tableName)
	if err := f.injected("DescribePITR"); err != nil {
		return false, err
	}
	stored, err := f.table(tableName)
	if err != nil {
		return false, err
	}
	return stored.pitr, nil
}

// CreateTable creates an ACTIVE table with the ARN of the fake account.
func (f *FakeDynamo) CreateTable(ctx context.Context, table awsapi.Table) (awsapi.Table, error) {
	f.Record("CreateTable", table.Name)
	if err := f.injected("CreateTable"); err != nil {
		return awsapi.Table{}, err
	}
	f.ensure()
	if _, exists := f.tables[table.Name]; exists {
		return awsapi.Table{}, awsapi.ErrAlreadyExists
	}
	created := table
	created.ARN = f.tableARN(table.Name)
	created.Status = "ACTIVE"
	f.tables[table.Name] = &fakeTable{table: created}
	return created, nil
}

// EnablePITR turns point-in-time recovery on for a table.
func (f *FakeDynamo) EnablePITR(ctx context.Context, tableName string) error {
	f.Record("EnablePITR", tableName)
	if err := f.injected("EnablePITR"); err != nil {
		return err
	}
	stored, err := f.table(tableName)
	if err != nil {
		return err
	}
	stored.pitr = true
	stored.table.PITREnabled = true
	return nil
}

// PutDeletionProtection toggles deletion protection of a table.
func (f *FakeDynamo) PutDeletionProtection(ctx context.Context, tableName string, enabled bool) error {
	f.Record("PutDeletionProtection", tableName)
	if err := f.injected("PutDeletionProtection"); err != nil {
		return err
	}
	stored, err := f.table(tableName)
	if err != nil {
		return err
	}
	stored.table.DeletionProtection = enabled
	return nil
}

// ensure initialises the map of a zero-value fake.
func (f *FakeDynamo) ensure() {
	if f.tables == nil {
		f.tables = map[string]*fakeTable{}
	}
}

// table returns the stored table, or ErrNotFound.
func (f *FakeDynamo) table(tableName string) (*fakeTable, error) {
	stored, ok := f.tables[tableName]
	if !ok {
		return nil, awsapi.ErrNotFound
	}
	return stored, nil
}

// tableARN synthesises the ARN of a table of the fake account.
func (f *FakeDynamo) tableARN(tableName string) string {
	return fmt.Sprintf("arn:aws:dynamodb:%s:%s:table/%s", regionOrDefault(f.Region), accountOrDefault(f.Account), tableName)
}
