/*
Copyright 2024-2025 the Unikorn Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package allocation

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/lipgloss/table"
	"github.com/spf13/cobra"

	"github.com/nscaledev/unicli/pkg/factory"
	"github.com/nscaledev/unicli/pkg/flags"
	"github.com/nscaledev/unicli/pkg/util"
	"github.com/unikorn-cloud/core/pkg/constants"
	identityv1 "github.com/unikorn-cloud/identity/pkg/apis/unikorn/v1alpha1"
	regionv1 "github.com/unikorn-cloud/region/pkg/apis/unikorn/v1alpha1"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

var allColumns = []string{"id", "resource-kind", "resource-name", "resource-id", "committed", "reserved", "organization", "project", "region"}

var defaultColumns = []string{"resource-kind", "resource-name", "committed", "reserved", "organization", "project", "region"}

type options struct {
	UnikornFlags *factory.UnikornFlags

	organization *flags.OrganizationFlags
	columns      []string
}

func (o *options) AddFlags(cmd *cobra.Command, factory *factory.Factory) error {
	if err := o.organization.AddFlags(cmd, factory, false); err != nil {
		return err
	}

	cmd.Flags().StringSliceVar(&o.columns, "columns", defaultColumns,
		fmt.Sprintf("Comma-separated list of columns to display. Available: %s", strings.Join(allColumns, ", ")))

	return nil
}

func (o *options) validate(ctx context.Context, cli client.Client) error {
	if err := o.organization.Validate(ctx, cli); err != nil {
		return err
	}

	for _, col := range o.columns {
		if !slices.Contains(allColumns, strings.ToLower(col)) {
			return fmt.Errorf("unknown column %q, available columns: %s", col, strings.Join(allColumns, ", "))
		}
	}

	return nil
}

func Command(factory *factory.Factory) *cobra.Command {
	unikornFlags := &factory.UnikornFlags
	organizationFlags := flags.NewOrganizationFlags(unikornFlags)

	o := options{
		UnikornFlags: unikornFlags,
		organization: organizationFlags,
	}

	cmd := &cobra.Command{
		Use:   "allocation [name]",
		Short: "Get allocations",
		Aliases: []string{
			"allocations",
			"alloc",
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()

			client, err := factory.Client()
			if err != nil {
				return err
			}

			if err := o.validate(ctx, client); err != nil {
				return err
			}

			if err := o.execute(ctx, client, args); err != nil {
				return err
			}

			return nil
		},
	}

	if err := o.AddFlags(cmd, factory); err != nil {
		panic(err)
	}

	return cmd
}

func shortKind(kind string) string {
	if i := strings.IndexByte(kind, '.'); i >= 0 {
		return kind[:i]
	}
	return kind
}

func formatAllocations(allocations []identityv1.ResourceAllocation) (string, string) {
	var committed, reserved []string

	for _, a := range allocations {
		label := a.Kind
		if a.Committed != nil {
			committed = append(committed, fmt.Sprintf("%s: %s", label, a.Committed.String()))
		}
		if a.Reserved != nil {
			reserved = append(reserved, fmt.Sprintf("%s: %s", label, a.Reserved.String()))
		}
	}

	return strings.Join(committed, ", "), strings.Join(reserved, ", ")
}

func (o *options) execute(ctx context.Context, cli client.Client, args []string) error {
	l := labels.Set{}

	if o.organization.Organization != nil {
		l[constants.OrganizationLabel] = o.organization.Organization.Name
	}

	namespaces := &corev1.NamespaceList{}
	if err := cli.List(ctx, namespaces); err != nil {
		return fmt.Errorf("failed to list namespaces: %w", err)
	}

	var allAllocations []identityv1.Allocation

	for _, namespace := range namespaces.Items {
		options := &client.ListOptions{
			LabelSelector: labels.SelectorFromSet(l),
			Namespace:     namespace.Name,
		}

		resources := &identityv1.AllocationList{}
		if err := cli.List(ctx, resources, options); err != nil {
			return fmt.Errorf("failed to list allocations in namespace %s: %w", namespace.Name, err)
		}

		allAllocations = append(allAllocations, resources.Items...)
	}

	orgNames, err := util.CreateOrganizationNameMap(ctx, cli, o.UnikornFlags.IdentityNamespace)
	if err != nil {
		return fmt.Errorf("failed to list organizations: %w", err)
	}

	projectNames, err := util.CreateProjectNameMap(ctx, cli)
	if err != nil {
		return fmt.Errorf("failed to list projects: %w", err)
	}

	regions := &regionv1.RegionList{}
	if err := cli.List(ctx, regions, &client.ListOptions{Namespace: o.UnikornFlags.RegionNamespace}); err != nil {
		return fmt.Errorf("failed to list regions: %w", err)
	}

	regionNames := make(map[string]string)
	for _, region := range regions.Items {
		regionNames[region.Name] = region.Labels[constants.NameLabel]
	}

	headerMap := map[string]string{
		"id":            "ID",
		"resource-kind": "Resource Kind",
		"resource-name": "Resource Name",
		"resource-id":   "Resource ID",
		"committed":     "Committed",
		"reserved":      "Reserved",
		"organization":  "Organization",
		"project":       "Project",
		"region":        "Region",
	}

	headers := make([]string, 0, len(o.columns))
	for _, col := range o.columns {
		headers = append(headers, headerMap[col])
	}

	t := table.New().
		Border(lipgloss.RoundedBorder()).
		BorderStyle(lipgloss.NewStyle().Foreground(lipgloss.Color("#1E3A8A"))).
		Headers(headers...).
		StyleFunc(func(row, col int) lipgloss.Style {
			if row == table.HeaderRow {
				return lipgloss.NewStyle().
					Bold(true).
					Foreground(lipgloss.Color("#FAFAFA")).
					Background(lipgloss.Color("#1E3A8A")).
					Padding(0, 1)
			}
			return lipgloss.NewStyle()
		})

	for i := range allAllocations {
		resource := &allAllocations[i]

		orgID := resource.Labels[constants.OrganizationLabel]
		orgName := orgNames[orgID]
		if orgName == "" {
			orgName = orgID
		}

		resourceKind := resource.Labels[constants.ReferencedResourceKindLabel]
		resourceID := resource.Labels[constants.ReferencedResourceIDLabel]

		// Look up the referenced resource's display name, project, and region.
		info := util.LookupResourceInfo(ctx, cli, resourceKind, resourceID)

		resourceName := info.DisplayName
		if resourceName == "" {
			resourceName = resourceID
		}

		projName := projectNames[info.ProjectID]
		if projName == "" {
			projName = info.ProjectID
		}

		regionName := regionNames[info.RegionID]
		if regionName == "" {
			regionName = info.RegionID
		}

		committed, reserved := formatAllocations(resource.Spec.Allocations)

		valueMap := map[string]string{
			"id":            resource.Name,
			"resource-kind": shortKind(resourceKind),
			"resource-name": resourceName,
			"resource-id":   resourceID,
			"committed":     committed,
			"reserved":      reserved,
			"organization":  orgName,
			"project":       projName,
			"region":        regionName,
		}

		var row []string
		for _, col := range o.columns {
			row = append(row, valueMap[col])
		}

		t.Row(row...)
	}

	fmt.Println(t)
	return nil
}
