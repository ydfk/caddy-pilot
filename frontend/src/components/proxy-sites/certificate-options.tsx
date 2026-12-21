import { Plus } from "lucide-react";
import { Controller, type Control, type FieldErrors } from "react-hook-form";

import type { CertificateProfile, CertificateProfilePayload } from "@/api/certificates";
import { dnsProviderNames, type DNSProvider, type DNSProviderPayload } from "@/api/dns-providers";
import { CertificateDialog } from "@/components/certificate-dialog";
import { DNSProviderDialog } from "@/components/dns-provider-dialog";
import { Input } from "@/components/ui/input";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import type { SiteFormValues } from "./site-form-data";

type Props = {
  onTypeChange: () => void;
  control: Control<SiteFormValues>;
  errors: FieldErrors<SiteFormValues>;
  certificateType: SiteFormValues["certificateType"];
  challengeType: SiteFormValues["acmeChallengeType"];
  profiles: CertificateProfile[];
  providers: DNSProvider[];
  onCreateCertificate: (payload: CertificateProfilePayload) => Promise<CertificateProfile>;
  onCreateDNSProvider: (payload: DNSProviderPayload) => Promise<DNSProvider>;
};

export function CertificateOptions({
  onTypeChange,
  control,
  errors,
  certificateType,
  challengeType,
  profiles,
  providers,
  onCreateCertificate,
  onCreateDNSProvider,
}: Props) {
  const availableProfiles = profiles.filter(
    (profile) =>
      profile.enabled &&
      profile.certificate_type === (certificateType === "profile" ? "single" : "wildcard")
  );
  const enabledProviders = providers.filter((provider) => provider.enabled);

  return (
    <div className="grid gap-4 rounded-lg border bg-muted/20 p-4 md:grid-cols-2">
      <Controller
        control={control}
        name="certificateType"
        render={({ field }) => (
          <Field>
            <FieldLabel>证书类型</FieldLabel>
            <Select
              value={field.value}
              onValueChange={(value) => {
                if (value !== field.value) onTypeChange();
                field.onChange(value);
              }}
            >
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectGroup>
                  <SelectItem value="single">自动申请域名证书</SelectItem>
                  <SelectItem value="profile">引用域名证书</SelectItem>
                  <SelectItem value="file">证书与私钥文件</SelectItem>
                  <SelectItem value="wildcard">通配符证书</SelectItem>
                </SelectGroup>
              </SelectContent>
            </Select>
          </Field>
        )}
      />

      {certificateType === "file" ? (
        <div className="grid gap-3 md:col-span-2 md:grid-cols-2">
          {(["certificateFile", "keyFile"] as const).map((name) => (
            <Controller
              key={name}
              control={control}
              name={name}
              render={({ field }) => (
                <Field>
                  <FieldLabel htmlFor={name}>
                    {name === "certificateFile" ? "证书链文件" : "私钥文件"}
                  </FieldLabel>
                  <Input
                    id={name}
                    {...field}
                    placeholder={
                      name === "certificateFile" ? "/certs/fullchain.pem" : "/certs/privkey.pem"
                    }
                  />
                  <FieldError errors={[errors[name]]} />
                </Field>
              )}
            />
          ))}
          <FieldDescription className="md:col-span-2">
            填写 Caddy 运行环境中的路径。使用容器时请先挂载文件，不要粘贴私钥内容。
          </FieldDescription>
        </div>
      ) : certificateType === "single" ? (
        <Controller
          control={control}
          name="acmeChallengeType"
          render={({ field }) => (
            <Field>
              <FieldLabel>验证方式</FieldLabel>
              <Select value={field.value} onValueChange={field.onChange}>
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectGroup>
                    <SelectItem value="http">自动验证（HTTP / TLS-ALPN）</SelectItem>
                    <SelectItem value="dns">DNS-01</SelectItem>
                  </SelectGroup>
                </SelectContent>
              </Select>
            </Field>
          )}
        />
      ) : (
        <Controller
          control={control}
          name="certificateProfileID"
          render={({ field }) => (
            <Field data-invalid={Boolean(errors.certificateProfileID) || undefined}>
              <FieldLabel>系统证书配置</FieldLabel>
              {availableProfiles.length ? (
                <Select value={field.value} onValueChange={field.onChange}>
                  <SelectTrigger aria-invalid={Boolean(errors.certificateProfileID)}>
                    <SelectValue placeholder="选择系统证书" />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      {availableProfiles.map((profile) => (
                        <SelectItem key={profile.id} value={profile.id}>
                          {profile.name}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
              ) : (
                <FieldDescription>没有可用的同类型证书。</FieldDescription>
              )}
              <CertificateDialog
                providers={providers}
                onCreateProvider={onCreateDNSProvider}
                trigger={
                  <Button type="button" variant="outline" size="sm">
                    <Plus data-icon="inline-start" />
                    直接新增证书
                  </Button>
                }
                onSave={onCreateCertificate}
              />
              <FieldError errors={[errors.certificateProfileID]} />
            </Field>
          )}
        />
      )}

      {certificateType === "single" && challengeType === "dns" ? (
        <Controller
          control={control}
          name="dnsProviderID"
          render={({ field }) => (
            <Field data-invalid={Boolean(errors.dnsProviderID) || undefined}>
              <FieldLabel>DNS Provider</FieldLabel>
              {enabledProviders.length ? (
                <Select value={field.value} onValueChange={field.onChange}>
                  <SelectTrigger aria-invalid={Boolean(errors.dnsProviderID)}>
                    <SelectValue placeholder="选择 DNS Provider" />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      {enabledProviders.map((provider) => (
                        <SelectItem key={provider.id} value={provider.id}>
                          {provider.name} · {dnsProviderNames[provider.provider_type]}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
              ) : (
                <FieldDescription>还没有可用的 DNS Provider。</FieldDescription>
              )}
              <DNSProviderDialog
                trigger={
                  <Button type="button" variant="outline" size="sm" className="w-fit">
                    <Plus data-icon="inline-start" />
                    新增 DNS Provider
                  </Button>
                }
                onSave={async (payload) => {
                  const created = await onCreateDNSProvider(payload);
                  field.onChange(created.id);
                }}
              />
              <FieldDescription>DNS-01 是验证方式，Provider 决定使用哪个账号。</FieldDescription>
              <FieldError errors={[errors.dnsProviderID]} />
            </Field>
          )}
        />
      ) : null}
    </div>
  );
}
